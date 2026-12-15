package repository

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jmoiron/sqlx"

	_ "github.com/go-sql-driver/mysql"

	"lunchorder/queries"
)

const testMealDate = "2030-01-15"

func openTestDB(t *testing.T) *sqlx.DB {
	t.Helper()
	env := map[string]string{}
	for _, k := range []string{"MYSQL_USER", "MYSQL_HOST", "MYSQL_PORT", "MYSQL_DATABASE"} {
		v := os.Getenv(k)
		if v == "" {
			t.Skipf("skipping: %s not set (real MySQL required, see MYSQL_* env vars)", k)
		}
		env[k] = v
	}
	if !strings.HasSuffix(env["MYSQL_DATABASE"], "_test") {
		t.Fatalf("refusing to wipe MYSQL_DATABASE=%q: name must end in _test", env["MYSQL_DATABASE"])
	}
	if os.Getenv("DATA_ENCRYPTION_KEY") == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DATA_ENCRYPTION_KEY", hex.EncodeToString(key))
	}
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true&multiStatements=true&charset=utf8mb4&collation=utf8mb4_unicode_ci",
		env["MYSQL_USER"], os.Getenv("MYSQL_PASSWORD"), env["MYSQL_HOST"], env["MYSQL_PORT"], env["MYSQL_DATABASE"])
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	driver, err := migratemysql.WithInstance(db.DB, &migratemysql.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	src, err := iofs.New(os.DirFS(".."), "migrations")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "mysql", driver)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate up: %v", err)
	}
	return db
}

func resetTables(t *testing.T, db *sqlx.DB, tables ...string) {
	t.Helper()
	for _, table := range tables {
		if _, err := db.Exec("DELETE FROM " + table); err != nil {
			t.Fatalf("reset %s: %v", table, err)
		}
	}
}

type fixture struct {
	db        *sqlx.DB
	requests  *DonationRequestRepository
	donations *DonationRepository
	mealID    uint
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := openTestDB(t)
	resetTables(t, db, "donation_request_meals", "donation_requests", "donations", "meals", "users")
	users := NewUserRepository(db)
	donations := NewDonationRepository(db, users)
	requests := NewDonationRequestRepository(db, users, donations)
	res, err := db.Exec("INSERT INTO meals (description, date) VALUES ('lunch', ?)", testMealDate)
	if err != nil {
		t.Fatal(err)
	}
	mealID, _ := res.LastInsertId()
	return &fixture{db: db, requests: requests, donations: donations, mealID: uint(mealID)}
}

func (f *fixture) user(t *testing.T, name string) uint {
	t.Helper()
	res, err := f.db.Exec("INSERT INTO users (name) VALUES (?)", name)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return uint(id)
}

func (f *fixture) donation(t *testing.T, donorID uint) uint {
	t.Helper()
	res, err := f.db.Exec("INSERT INTO donations (meal_id, donor_id) VALUES (?, ?)", f.mealID, donorID)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return uint(id)
}

func (f *fixture) pendingRequest(t *testing.T, requesterID uint) uint {
	t.Helper()
	res, err := f.db.Exec("INSERT INTO donation_requests (requester_id, status) VALUES (?, 'pending')", requesterID)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := f.db.Exec("INSERT INTO donation_request_meals (donation_request_id, meal_id) VALUES (?, ?)", id, f.mealID); err != nil {
		t.Fatal(err)
	}
	return uint(id)
}

type requestRow struct {
	ID          uint   `db:"id"`
	RequesterID uint   `db:"requester_id"`
	Status      string `db:"status"`
	DonationID  *uint  `db:"donation_id"`
}

type donationRow struct {
	ID          uint  `db:"id"`
	RecipientID *uint `db:"recipient_id"`
}

func (f *fixture) violations(t *testing.T) []string {
	t.Helper()
	var reqs []requestRow
	if err := f.db.Select(&reqs, "SELECT id, requester_id, status, donation_id FROM donation_requests"); err != nil {
		t.Fatal(err)
	}
	var dons []donationRow
	if err := f.db.Select(&dons, "SELECT id, recipient_id FROM donations"); err != nil {
		t.Fatal(err)
	}
	recipient := map[uint]*uint{}
	claimedBy := map[uint]int{}
	for _, d := range dons {
		recipient[d.ID] = d.RecipientID
		if d.RecipientID != nil {
			claimedBy[*d.RecipientID]++
		}
	}
	var out []string
	fulfilledPerDonation := map[uint]int{}
	fulfilledPerRequester := map[uint]int{}
	for _, r := range reqs {
		if r.Status != "fulfilled" {
			continue
		}
		fulfilledPerRequester[r.RequesterID]++
		if r.DonationID == nil {
			out = append(out, fmt.Sprintf("request %d fulfilled without donation", r.ID))
			continue
		}
		fulfilledPerDonation[*r.DonationID]++
		rec := recipient[*r.DonationID]
		if rec == nil || *rec != r.RequesterID {
			got := "NULL"
			if rec != nil {
				got = fmt.Sprint(*rec)
			}
			out = append(out, fmt.Sprintf("request %d (requester %d) fulfilled with donation %d whose recipient is %s", r.ID, r.RequesterID, *r.DonationID, got))
		}
	}
	for id, n := range fulfilledPerDonation {
		if n > 1 {
			out = append(out, fmt.Sprintf("donation %d fulfills %d requests", id, n))
		}
	}
	for _, r := range reqs {
		if claimedBy[r.RequesterID] > fulfilledPerRequester[r.RequesterID] {
			out = append(out, fmt.Sprintf("requester %d holds %d donations for %d fulfilled requests", r.RequesterID, claimedBy[r.RequesterID], fulfilledPerRequester[r.RequesterID]))
			break
		}
	}
	return out
}

func waitForLockWait(t *testing.T, db *sqlx.DB) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := db.Get(&n, "SELECT COUNT(*) FROM performance_schema.data_lock_waits"); err != nil {
			t.Fatalf("read lock waits: %v", err)
		}
		if n > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fulfill pass never blocked on the donation row lock")
}

func TestFulfillDoesNotMarkFulfilledWhenDonationClaimedByAnotherActor(t *testing.T) {
	f := newFixture(t)
	donor := f.user(t, "donor")
	requester := f.user(t, "requester")
	other := f.user(t, "other")
	donationID := f.donation(t, donor)
	requestID := f.pendingRequest(t, requester)

	lock, err := f.db.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	var locked uint
	if err := lock.Get(&locked, "SELECT id FROM donations WHERE id = ? FOR UPDATE", donationID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.requests.CheckAndFulfillDonationRequests() }()

	waitForLockWait(t, f.db)
	if _, err := lock.Exec("UPDATE donations SET recipient_id = ? WHERE id = ?", other, donationID); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("fulfill pass: %v", err)
	}

	var req requestRow
	if err := f.db.Get(&req, "SELECT id, requester_id, status, donation_id FROM donation_requests WHERE id = ?", requestID); err != nil {
		t.Fatal(err)
	}
	if req.Status != "pending" {
		t.Errorf("request status = %q, want pending: donation %d was claimed by user %d, not requester %d", req.Status, donationID, other, requester)
	}
	if v := f.violations(t); len(v) > 0 {
		t.Errorf("invariant violations: %v", v)
	}
}

func TestFulfillPassIsIdempotent(t *testing.T) {
	f := newFixture(t)
	donor := f.user(t, "donor")
	first := f.user(t, "first")
	second := f.user(t, "second")
	f.donation(t, donor)
	f.pendingRequest(t, first)
	f.pendingRequest(t, second)

	for i := 0; i < 3; i++ {
		if err := f.requests.CheckAndFulfillDonationRequests(); err != nil {
			t.Fatal(err)
		}
	}

	fulfilled, err := f.requests.GetDonationRequestsByStatus("fulfilled")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := f.requests.GetDonationRequestsByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(fulfilled) != 1 || len(pending) != 1 {
		t.Errorf("fulfilled=%d pending=%d, want 1 and 1", len(fulfilled), len(pending))
	}
	if v := f.violations(t); len(v) > 0 {
		t.Errorf("invariant violations: %v", v)
	}
}

func TestConcurrentFulfillPassesAndManualClaimConverge(t *testing.T) {
	const iterations = 2000
	f := newFixture(t)
	donor := f.user(t, "donor")
	requester := f.user(t, "requester")
	manual := f.user(t, "manual")

	bad := 0
	for i := 0; i < iterations; i++ {
		resetTables(t, f.db, "donation_request_meals", "donation_requests", "donations")
		donationID := f.donation(t, donor)
		f.pendingRequest(t, requester)

		var wg sync.WaitGroup
		start := make(chan struct{})
		run := func(fn func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				fn()
			}()
		}
		run(func() { _ = f.requests.CheckAndFulfillDonationRequests() })
		run(func() { _ = f.requests.CheckAndFulfillDonationRequests() })
		run(func() { _, _ = f.db.Exec(queries.ClaimDonation, manual, donationID) })
		close(start)
		wg.Wait()

		if v := f.violations(t); len(v) > 0 {
			bad++
			if bad == 1 {
				t.Logf("first violation at iteration %d: %v", i, v)
			}
		}
	}
	t.Logf("violating iterations: %d/%d", bad, iterations)
	if bad > 0 {
		t.Errorf("%d/%d iterations violated invariants", bad, iterations)
	}
}

func TestFulfillSkipsRequestAlreadyFulfilledByAnotherPass(t *testing.T) {
	f := newFixture(t)
	donor1 := f.user(t, "donor1")
	donor2 := f.user(t, "donor2")
	requester := f.user(t, "requester")
	first := f.donation(t, donor1)
	f.donation(t, donor2)
	requestID := f.pendingRequest(t, requester)

	lock, err := f.db.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	var locked uint
	if err := lock.Get(&locked, "SELECT id FROM donation_requests WHERE id = ? FOR UPDATE", requestID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.requests.CheckAndFulfillDonationRequests() }()

	waitForLockWait(t, f.db)
	if _, err := lock.Exec("UPDATE donations SET recipient_id = ? WHERE id = ?", requester, first); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec("UPDATE donation_requests SET status = 'fulfilled', donation_id = ? WHERE id = ?", first, requestID); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("fulfill pass: %v", err)
	}

	if v := f.violations(t); len(v) > 0 {
		t.Errorf("invariant violations: %v", v)
	}
	var unclaimed int
	if err := f.db.Get(&unclaimed, "SELECT COUNT(*) FROM donations WHERE recipient_id IS NULL"); err != nil {
		t.Fatal(err)
	}
	if unclaimed != 1 {
		t.Errorf("unclaimed donations = %d, want 1", unclaimed)
	}
}

func setLockWaitTimeout(t *testing.T, db *sqlx.DB, seconds int) {
	t.Helper()
	var previous int
	if err := db.Get(&previous, "SELECT @@GLOBAL.innodb_lock_wait_timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(fmt.Sprintf("SET GLOBAL innodb_lock_wait_timeout = %d", seconds)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(fmt.Sprintf("SET GLOBAL innodb_lock_wait_timeout = %d", previous)); err != nil {
			t.Errorf("restore innodb_lock_wait_timeout: %v", err)
		}
	})
	db.SetMaxIdleConns(0)
	var session int
	if err := db.Get(&session, "SELECT @@SESSION.innodb_lock_wait_timeout"); err != nil {
		t.Fatal(err)
	}
	if session != seconds {
		t.Fatalf("pool session innodb_lock_wait_timeout = %d, want %d", session, seconds)
	}
}

func TestFulfillPassContinuesPastRequestWhoseTransactionFails(t *testing.T) {
	f := newFixture(t)
	setLockWaitTimeout(t, f.db, 1)
	donor := f.user(t, "donor")
	requesterA := f.user(t, "requesterA")
	requesterB := f.user(t, "requesterB")

	res, err := f.db.Exec("INSERT INTO meals (description, date) VALUES ('dinner', ?)", testMealDate)
	if err != nil {
		t.Fatal(err)
	}
	secondMeal, _ := res.LastInsertId()
	donationA := f.donation(t, donor)
	res, err = f.db.Exec("INSERT INTO donations (meal_id, donor_id) VALUES (?, ?)", secondMeal, donor)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	donationB := uint(id)

	requestA := f.pendingRequest(t, requesterA)
	requestB := f.pendingRequest(t, requesterB)
	if _, err := f.db.Exec("UPDATE donation_request_meals SET meal_id = ? WHERE donation_request_id = ?", secondMeal, requestB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE donation_requests SET created_at = '2030-01-01 00:00:00' WHERE id = ?", requestA); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE donation_requests SET created_at = '2030-01-01 00:00:01' WHERE id = ?", requestB); err != nil {
		t.Fatal(err)
	}

	lock, err := f.db.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	var locked uint
	if err := lock.Get(&locked, "SELECT id FROM donation_requests WHERE id = ? FOR UPDATE", requestA); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.requests.CheckAndFulfillDonationRequests() }()
	waitForLockWait(t, f.db)
	passErr := <-done

	if passErr == nil {
		t.Error("fulfill pass returned nil, want the failed request's error")
	} else if !strings.Contains(passErr.Error(), "1205") {
		t.Errorf("fulfill pass error = %v, want lock wait timeout (1205)", passErr)
	}

	var reqA, reqB requestRow
	query := "SELECT id, requester_id, status, donation_id FROM donation_requests WHERE id = ?"
	if err := f.db.Get(&reqA, query, requestA); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Get(&reqB, query, requestB); err != nil {
		t.Fatal(err)
	}
	if reqA.Status != "pending" {
		t.Errorf("request A status = %q, want pending", reqA.Status)
	}
	if reqB.Status != "fulfilled" || reqB.DonationID == nil || *reqB.DonationID != donationB {
		t.Errorf("request B = %+v, want fulfilled with donation %d", reqB, donationB)
	}
	var recipientA, recipientB *uint
	if err := f.db.Get(&recipientA, "SELECT recipient_id FROM donations WHERE id = ?", donationA); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Get(&recipientB, "SELECT recipient_id FROM donations WHERE id = ?", donationB); err != nil {
		t.Fatal(err)
	}
	if recipientA != nil {
		t.Errorf("donation A recipient = %d, want unclaimed", *recipientA)
	}
	if recipientB == nil || *recipientB != requesterB {
		t.Errorf("donation B recipient = %v, want requester B (%d)", recipientB, requesterB)
	}
}

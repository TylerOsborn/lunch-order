package handlers

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jmoiron/sqlx"

	"lunchorder/repository"
	"lunchorder/service"
)

type identityEnv struct {
	db       *sqlx.DB
	userRepo *repository.UserRepository
	donation *DonationHandler
	request  *DonationRequestHandler
}

func newIdentityEnv(t *testing.T) *identityEnv {
	t.Helper()

	var missing []string
	for _, k := range []string{"MYSQL_USER", "MYSQL_HOST", "MYSQL_PORT", "MYSQL_DATABASE", "DATA_ENCRYPTION_KEY"} {
		if _, ok := os.LookupEnv(k); !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		t.Skipf("skipping: real MySQL env not set, missing %v", missing)
	}
	if !strings.HasSuffix(os.Getenv("MYSQL_DATABASE"), "_test") {
		t.Fatalf("refusing to wipe MYSQL_DATABASE=%q: name must end in _test", os.Getenv("MYSQL_DATABASE"))
	}

	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true&multiStatements=true&charset=utf8mb4&collation=utf8mb4_unicode_ci",
		os.Getenv("MYSQL_USER"), os.Getenv("MYSQL_PASSWORD"), os.Getenv("MYSQL_HOST"), os.Getenv("MYSQL_PORT"), os.Getenv("MYSQL_DATABASE"))
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatalf("connect mysql: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	driver, err := migratemysql.WithInstance(db.DB, &migratemysql.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	src, err := iofs.New(os.DirFS("../migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "mysql", driver)
	if err != nil {
		t.Fatalf("migration instance: %v", err)
	}
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate up: %v", err)
	}

	for _, table := range []string{"donation_request_meals", "donation_requests", "donations", "meals", "users"} {
		if _, err := db.Exec("DELETE FROM " + table); err != nil {
			t.Fatalf("clean %s: %v", table, err)
		}
	}

	userRepo := repository.NewUserRepository(db)
	mealRepo := repository.NewMealRepository(db)
	donationRepo := repository.NewDonationRepository(db, userRepo)
	requestRepo := repository.NewDonationRequestRepository(db, userRepo, donationRepo)
	donationSvc := service.NewDonationService(donationRepo, mealRepo, userRepo)
	requestSvc := service.NewDonationRequestService(requestRepo, donationRepo, userRepo)

	return &identityEnv{
		db:       db,
		userRepo: userRepo,
		donation: NewDonationHandler(donationSvc, requestSvc),
		request:  NewDonationRequestHandler(requestSvc),
	}
}

func (e *identityEnv) user(t *testing.T, name string) *repository.User {
	t.Helper()
	res, err := e.db.Exec("INSERT INTO users (name) VALUES (?)", name)
	if err != nil {
		t.Fatalf("insert user %s: %v", name, err)
	}
	id, _ := res.LastInsertId()
	u, err := e.userRepo.GetUserByID(uint(id))
	if err != nil {
		t.Fatalf("load user %s: %v", name, err)
	}
	return u
}

func (e *identityEnv) meal(t *testing.T, description string) uint {
	t.Helper()
	res, err := e.db.Exec("INSERT INTO meals (description, date) VALUES (?, CURDATE())", description)
	if err != nil {
		t.Fatalf("insert meal: %v", err)
	}
	id, _ := res.LastInsertId()
	return uint(id)
}

func (e *identityEnv) donate(t *testing.T, donor *repository.User, mealID uint) uint {
	t.Helper()
	res, err := e.db.Exec("INSERT INTO donations (meal_id, donor_id) VALUES (?, ?)", mealID, donor.ID)
	if err != nil {
		t.Fatalf("insert donation: %v", err)
	}
	id, _ := res.LastInsertId()
	return uint(id)
}

func (e *identityEnv) engineFor(user *repository.User) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user", user)
		c.Next()
	})
	r.POST("/Api/Donation", e.donation.HandleDonateMeal)
	r.POST("/Api/Donation/Claim", e.donation.HandleDonationClaim)
	r.GET("/Api/Donation/Claim", e.donation.HandleGetDonationClaim)
	r.POST("/Api/DonationRequest", e.request.HandleCreateDonationRequest)
	r.GET("/Api/DonationRequest/User", e.request.HandleGetUserDonationRequests)
	return r
}

func do(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func (e *identityEnv) userCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.Get(&n, "SELECT COUNT(*) FROM users"); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *identityEnv) today(t *testing.T) string {
	t.Helper()
	var d string
	if err := e.db.Get(&d, "SELECT DATE_FORMAT(CURDATE(), '%Y-%m-%d')"); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDonationIdentityComesFromAuthenticatedUser(t *testing.T) {
	e := newIdentityEnv(t)
	a := e.user(t, "Alice")
	e.user(t, "Bob")
	meal := e.meal(t, "Pasta")

	w := do(e.engineFor(a), http.MethodPost, "/Api/Donation", fmt.Sprintf(`{"mealId":%d,"donorName":"Bob"}`, meal))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var donorID uint
	if err := e.db.Get(&donorID, "SELECT donor_id FROM donations WHERE meal_id = ?", meal); err != nil {
		t.Fatalf("read donation: %v", err)
	}
	if donorID != a.ID {
		t.Errorf("donor_id = %d, want authenticated user %d (body named Bob)", donorID, a.ID)
	}

	c := e.user(t, "Carol")
	before := e.userCount(t)
	w = do(e.engineFor(c), http.MethodPost, "/Api/Donation", fmt.Sprintf(`{"mealId":%d,"donorName":"Mallory"}`, meal))
	if got := e.userCount(t); got != before {
		t.Errorf("user count = %d, want %d: unknown body name must not create a user (status %d)", got, before, w.Code)
	}
}

func TestClaimIdentityComesFromAuthenticatedUser(t *testing.T) {
	e := newIdentityEnv(t)
	a := e.user(t, "Alice")
	e.user(t, "Bob")
	donor := e.user(t, "Dana")
	donationID := e.donate(t, donor, e.meal(t, "Soup"))

	w := do(e.engineFor(a), http.MethodPost, "/Api/Donation/Claim", fmt.Sprintf(`{"donationId":%d,"name":"Bob"}`, donationID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var recipient sql.NullInt64
	if err := e.db.Get(&recipient, "SELECT recipient_id FROM donations WHERE id = ?", donationID); err != nil {
		t.Fatalf("read donation: %v", err)
	}
	if !recipient.Valid || uint(recipient.Int64) != a.ID {
		t.Errorf("recipient_id = %v, want authenticated user %d (body named Bob)", recipient, a.ID)
	}

	other := e.donate(t, e.user(t, "Erin"), e.meal(t, "Salad"))
	before := e.userCount(t)
	do(e.engineFor(a), http.MethodPost, "/Api/Donation/Claim", fmt.Sprintf(`{"donationId":%d,"name":"Mallory"}`, other))
	if got := e.userCount(t); got != before {
		t.Errorf("user count = %d, want %d: unknown body name must not create a user", got, before)
	}
}

func TestDonationRequestIdentityComesFromAuthenticatedUser(t *testing.T) {
	e := newIdentityEnv(t)
	a := e.user(t, "Alice")
	e.user(t, "Bob")
	meal := e.meal(t, "Tacos")

	w := do(e.engineFor(a), http.MethodPost, "/Api/DonationRequest", fmt.Sprintf(`{"requesterName":"Bob","mealIds":[%d]}`, meal))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var requesterID uint
	if err := e.db.Get(&requesterID, "SELECT requester_id FROM donation_requests"); err != nil {
		t.Fatalf("read request: %v", err)
	}
	if requesterID != a.ID {
		t.Errorf("requester_id = %d, want authenticated user %d (body named Bob)", requesterID, a.ID)
	}

	c := e.user(t, "Carol")
	before := e.userCount(t)
	do(e.engineFor(c), http.MethodPost, "/Api/DonationRequest", fmt.Sprintf(`{"requesterName":"Mallory","mealIds":[%d]}`, meal))
	if got := e.userCount(t); got != before {
		t.Errorf("user count = %d, want %d: unknown body name must not create a user", got, before)
	}
}

func TestReadEndpointsIgnoreNameQuery(t *testing.T) {
	e := newIdentityEnv(t)
	a := e.user(t, "Alice")
	b := e.user(t, "Bob")
	donationID := e.donate(t, e.user(t, "Dana"), e.meal(t, "Curry"))
	if _, err := e.db.Exec("UPDATE donations SET recipient_id = ? WHERE id = ?", b.ID, donationID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("INSERT INTO donation_requests (requester_id, status) VALUES (?, 'pending')", b.ID); err != nil {
		t.Fatal(err)
	}

	w := do(e.engineFor(a), http.MethodGet, "/Api/Donation/Claim?name=Bob", "")
	if w.Code == http.StatusOK {
		t.Errorf("GET /Donation/Claim?name=Bob as Alice returned Bob's claim: %s", w.Body.String())
	}

	w = do(e.engineFor(a), http.MethodGet, "/Api/DonationRequest/User?name=Bob&date="+e.today(t), "")
	if bytes.Contains(w.Body.Bytes(), []byte("Bob")) {
		t.Errorf("GET /DonationRequest/User?name=Bob as Alice leaked Bob's requests: %s", w.Body.String())
	}

	w = do(e.engineFor(b), http.MethodGet, "/Api/Donation/Claim", "")
	if w.Code != http.StatusOK {
		t.Errorf("GET /Donation/Claim as Bob without name: status = %d, body = %s", w.Code, w.Body.String())
	}
}

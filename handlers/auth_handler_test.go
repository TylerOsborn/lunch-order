package handlers

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jmoiron/sqlx"

	"lunchorder/repository"
)

const legacyDefaultSecret = "default_secret_key_change_me"

type noUserDriver struct{}

func (noUserDriver) Open(string) (driver.Conn, error) { return noUserConn{}, nil }

type noUserConn struct{}

func (noUserConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no rows") }
func (noUserConn) Close() error                        { return nil }
func (noUserConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }

func init() {
	sql.Register("nouser", noUserDriver{})
}

func newUserRepo(t *testing.T) *repository.UserRepository {
	t.Helper()
	t.Setenv("DATA_ENCRYPTION_KEY", strings.Repeat("ab", 32))
	db, err := sql.Open("nouser", "")
	if err != nil {
		t.Fatal(err)
	}
	return repository.NewUserRepository(sqlx.NewDb(db, "mysql"))
}

func signWith(t *testing.T, secret string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"id":  1,
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func callProtected(t *testing.T, mw gin.HandlerFunc, tokenString string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/Api/Me", mw, func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/Api/Me", nil)
	req.AddCookie(&http.Cookie{Name: "auth_token", Value: tokenString})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestJWTSecretSetAfterProcessStart(t *testing.T) {
	const configured = "secret-loaded-from-dotenv-after-init"
	t.Setenv("JWT_SECRET", configured)
	repo := newUserRepo(t)
	h, err := NewAuthHandler(repo)
	if err != nil {
		t.Fatal(err)
	}
	mw := h.AuthMiddleware()

	loginToken, err := h.generateJWT(&repository.User{ID: 1})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("login token is signed with the configured secret", func(t *testing.T) {
		_, err := jwt.Parse(loginToken, func(*jwt.Token) (interface{}, error) { return []byte(configured), nil })
		if err != nil {
			t.Fatalf("login token does not verify with configured secret: %v", err)
		}
	})

	t.Run("login token passes the middleware", func(t *testing.T) {
		rec := callProtected(t, mw, loginToken)
		if strings.Contains(rec.Body.String(), "invalid token") {
			t.Fatalf("login token rejected: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("token signed with legacy default secret is rejected", func(t *testing.T) {
		rec := callProtected(t, mw, signWith(t, legacyDefaultSecret))
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid token") {
			t.Fatalf("legacy-secret token not rejected as invalid: %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestNewAuthHandlerRequiresJWTSecret(t *testing.T) {
	t.Setenv("JWT_SECRET", "")
	h, err := NewAuthHandler(newUserRepo(t))
	if err == nil {
		t.Fatalf("expected error when JWT_SECRET is missing, got handler %v", h)
	}
	if h != nil {
		t.Fatalf("expected nil handler on error, got %v", h)
	}
}

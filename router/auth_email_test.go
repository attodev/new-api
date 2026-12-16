package router

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type authEmailTransport func(*http.Request) (*http.Response, error)

func (f authEmailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// serveTestSMTP accepts mail on a local port. The returned function reports the
// recipients since its last call.
func serveTestSMTP(t *testing.T) func() []string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server, port, from := common.SMTPServer, common.SMTPPort, common.SMTPFrom
	account, token := common.SMTPAccount, common.SMTPToken
	ssl, startTLS := common.SMTPSSLEnabled, common.SMTPStartTLSEnabled
	common.SMTPServer, common.SMTPPort, common.SMTPFrom = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port, "sender@example.org"
	common.SMTPAccount, common.SMTPToken = "", ""
	common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = false, false
	var mutex sync.Mutex
	var recipients []string
	receive := func(connection net.Conn) {
		defer connection.Close()
		_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
		client := textproto.NewConn(connection)
		_ = client.PrintfLine("220 localhost ESMTP")
		for {
			line, err := client.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "RCPT TO:"):
				mutex.Lock()
				recipients = append(recipients, strings.Trim(strings.TrimPrefix(line, "RCPT TO:"), "<>"))
				mutex.Unlock()
			case line == "DATA":
				_ = client.PrintfLine("354 Send message")
				if _, err := io.ReadAll(client.DotReader()); err != nil {
					return
				}
			case line == "QUIT":
				_ = client.PrintfLine("221 Goodbye")
				return
			}
			_ = client.PrintfLine("250 OK")
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			receive(connection)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		common.SMTPServer, common.SMTPPort, common.SMTPFrom = server, port, from
		common.SMTPAccount, common.SMTPToken = account, token
		common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = ssl, startTLS
	})
	return func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		got := recipients
		recipients = nil
		return got
	}
}

func TestPublicEmailDeliveryRequiresEnabledFlowAndTurnstile(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	setupRelayRouterTestDB(t)
	const newEmail, existingEmail = "new@example.org", "existing@example.org"
	require.NoError(t, model.DB.Create(&model.User{
		Username: "existing", Email: existingEmail, Status: common.UserStatusEnabled,
	}).Error)

	previousRegister, previousPasswordRegister := common.RegisterEnabled, common.PasswordRegisterEnabled
	previousEmail, previousLogin := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	previousTurnstile, previousSecret := common.TurnstileCheckEnabled, common.TurnstileSecretKey
	previousOptions, previousTransport := common.OptionMap, http.DefaultTransport
	previousRedis, previousRDB := common.RedisEnabled, common.RDB
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled = previousRegister, previousPasswordRegister
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = previousEmail, previousLogin
		common.TurnstileCheckEnabled, common.TurnstileSecretKey = previousTurnstile, previousSecret
		common.OptionMap, http.DefaultTransport = previousOptions, previousTransport
		common.RedisEnabled, common.RDB = previousRedis, previousRDB
		_ = client.Close()
	})
	common.RedisEnabled, common.RDB = true, client
	recipients := serveTestSMTP(t)
	engine := gin.New()
	SetApiRouter(engine)

	for _, tc := range []struct {
		name, path string
		disable    *bool
		turnstile  bool
		token      string
		send       bool
	}{
		{name: "registration disabled", path: "/api/verification", disable: &common.RegisterEnabled},
		{name: "password registration disabled", path: "/api/verification", disable: &common.PasswordRegisterEnabled},
		{name: "email verification disabled", path: "/api/verification", disable: &common.EmailVerificationEnabled},
		{name: "password login disabled", path: "/api/reset_password", disable: &common.PasswordLoginEnabled},
		{name: "registration without challenge", path: "/api/verification", turnstile: true},
		{name: "reset without challenge", path: "/api/reset_password", turnstile: true},
		{name: "expired challenge", path: "/api/verification", turnstile: true, token: "expired"},
		{name: "replayed challenge", path: "/api/reset_password", turnstile: true, token: "duplicate"},
		{name: "malformed verification", path: "/api/reset_password", turnstile: true, token: "malformed"},
		{name: "missing secret", path: "/api/verification", turnstile: true, token: "unconfigured"},
		{name: "verification service unavailable", path: "/api/verification", turnstile: true, token: "unavailable"},
		{name: "verified registration", path: "/api/verification", turnstile: true, token: "valid", send: true},
		{name: "verified reset", path: "/api/reset_password", turnstile: true, token: "valid", send: true},
		{name: "registration without password login", path: "/api/verification", disable: &common.PasswordLoginEnabled, send: true},
		{name: "reset with registration closed", path: "/api/reset_password", disable: &common.RegisterEnabled, send: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server.FlushAll()
			common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
			common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
			if tc.disable != nil {
				*tc.disable = false
			}
			common.TurnstileCheckEnabled = tc.turnstile
			common.TurnstileSecretKey = "test-secret"
			if tc.token == "unconfigured" {
				common.TurnstileSecretKey = ""
			}
			email, purpose := newEmail, common.EmailVerificationPurpose
			if tc.path == "/api/reset_password" {
				email, purpose = existingEmail, common.PasswordResetPurpose
			}
			common.RegisterVerificationCodeWithKey(email, "previous", purpose)
			t.Cleanup(func() { common.DeleteKey(email, purpose) })
			recipients()
			http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, `{"success":true}`
				switch req.URL.Host {
				case "challenges.cloudflare.com":
					require.True(t, tc.turnstile)
					require.NotEmpty(t, tc.token)
					require.NoError(t, req.ParseForm())
					assert.Equal(t, tc.token, req.PostForm.Get("response"))
					assert.Equal(t, "test-secret", req.PostForm.Get("secret"))
					switch tc.token {
					case "expired", "duplicate":
						body = `{"success":false,"error-codes":["timeout-or-duplicate"]}`
					case "unavailable":
						status = http.StatusServiceUnavailable
					case "malformed":
						body = `{"success":true}invalid`
					}
				default:
					t.Fatalf("unexpected request to %s", req.URL.Host)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path+"?email="+email+"&turnstile="+tc.token, nil)
			engine.ServeHTTP(rec, req)
			require.NoError(t, controller.WaitForAccountEmails(t.Context()))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
			var result struct{ Success bool }
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
			assert.Equal(t, tc.send, result.Success, rec.Body.String())
			if tc.send {
				assert.Equal(t, []string{email}, recipients())
			} else {
				assert.Empty(t, recipients())
				assert.True(t, common.VerifyCodeWithKey(email, "previous", purpose), "a rejected request must not replace an existing code")
			}
		})
	}

	recipients()
	t.Run("reset requests share the email cooldown even for unknown addresses", func(t *testing.T) {
		server.FlushAll()
		common.PasswordLoginEnabled, common.TurnstileCheckEnabled = true, false
		http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
			t.Errorf("unexpected request to %s for unknown address", req.URL.Host)
			return nil, assert.AnError
		})
		t.Cleanup(func() { assert.Empty(t, recipients()) })
		for _, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+newEmail, nil))
			require.NoError(t, controller.WaitForAccountEmails(t.Context()))
			require.Equal(t, want, rec.Code)
			if want == http.StatusOK {
				assert.JSONEq(t, `{"success":true,"message":""}`, rec.Body.String())
			}
		}
	})
}

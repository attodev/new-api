package controller

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// rejectSMTPDelivery serves one SMTP exchange that reads the message, calls
// onMessage and then refuses the mail.
func rejectSMTPDelivery(t *testing.T, onMessage func(message string)) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	common.SMTPPort = listener.Addr().(*net.TCPAddr).Port
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close()
		_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
		client := textproto.NewConn(connection)
		_ = client.PrintfLine("220 localhost ESMTP")
		for {
			line, err := client.ReadLine()
			if err != nil {
				return
			}
			if line != "DATA" {
				_ = client.PrintfLine("250 OK")
				continue
			}
			_ = client.PrintfLine("354 Send message")
			message, err := io.ReadAll(client.DotReader())
			if err != nil {
				return
			}
			onMessage(string(message))
			_ = client.PrintfLine("554 rejected")
			return
		}
	}()
}

// openAccountEmailFlows enables every setting the public account emails need.
func openAccountEmailFlows(t *testing.T) {
	t.Helper()
	register, password := common.RegisterEnabled, common.PasswordRegisterEnabled
	verification, login := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled = register, password
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, login
	})
}

func TestPasswordResetUsesStoredEmailAndSingleUseToken(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))
	previousDB, previousRedis, previousServerAddress, previousValidMinutes := model.DB, common.RedisEnabled, system_setting.ServerAddress, common.VerificationValidMinutes
	previousLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	model.DB, common.RedisEnabled, system_setting.ServerAddress = db, false, "https://gateway.example"
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		system_setting.ServerAddress = previousServerAddress
		common.VerificationValidMinutes = previousValidMinutes
		common.PasswordLoginEnabled = previousLogin
		common.DeleteKey("victim+tag@example.com", common.PasswordResetPurpose)
		common.DeleteKey("victim+tag@exámple.com", common.PasswordResetPurpose)
	})

	originalHash, err := common.HashAccountPassword("OriginalPass123!")
	require.NoError(t, err)
	victim := model.User{
		Username:    "victim",
		Password:    originalHash,
		Email:       "Victim+Tag@Example.com",
		AffCode:     "vic1",
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&victim).Error)
	// Also ensure a look-alike email stored alongside does not confuse lookup.
	require.NoError(t, db.Create(&model.User{
		Username: "other",
		Password: originalHash,
		Email:    "victim+tag@exàmple.com",
		AffCode:  "oth1",
		Status:   common.UserStatusEnabled,
	}).Error)

	mailbox := newSecurityMailbox(t)
	delivered := func(receiver string) []string {
		mailbox.mutex.Lock()
		defer mailbox.mutex.Unlock()
		return slices.Clone(mailbox.mail[receiver])
	}
	tokenRe := regexp.MustCompile(`https://gateway\.example/user/reset\?email=([^&'"<\s]+)&token=([0-9a-f]+)`)

	// 1. Accent look-alike address does not match victim and sends no mail.
	resp := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@exámple.com"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	assert.Contains(t, resp.Body.String(), `"success":true`)
	mailbox.mutex.Lock()
	assert.Empty(t, mailbox.mail)
	mailbox.mutex.Unlock()

	// 2. Preserve the mailbox on file for delivery, but use the normalized key in the URL.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("VICTIM+TAG@EXAMPLE.COM"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	require.Len(t, delivered(victim.Email), 1)
	matches := tokenRe.FindStringSubmatch(delivered(victim.Email)[0])
	require.Len(t, matches, 3)
	assert.Equal(t, url.QueryEscape("victim+tag@example.com"), matches[1])
	token := matches[2]

	// Closing password login must also block redemption of a previously issued link.
	common.PasswordLoginEnabled = false
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Contains(t, resp.Body.String(), `"message_key":"Password login has been disabled by administrator"`)
	common.PasswordLoginEnabled = true

	// 3. Redeeming with look-alike email fails even with the real token.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@exámple.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 4. Redeeming once with the real email resets the password and rotates auth version.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"Victim+Tag@Example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	var resetResp struct {
		Success bool   `json:"success"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Success)
	require.NotEmpty(t, resetResp.Data)

	var updated model.User
	require.NoError(t, db.First(&updated, victim.Id).Error)
	assert.True(t, common.ValidatePasswordAndHash(resetResp.Data, updated.Password))
	assert.False(t, common.ValidatePasswordAndHash("OriginalPass123!", updated.Password))
	assert.Equal(t, int64(2), updated.AuthVersion)

	// 5. Replaying the same token is rejected.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 6. A failed delivery leaves no usable code behind, and a late failure must
	// not revoke the code issued by a newer request.
	for _, replace := range []bool{false, true} {
		replacementCode := common.GenerateVerificationCode(0)
		failedCodes := make(chan string, 1)
		rejectSMTPDelivery(t, func(message string) {
			failedCode := ""
			if failedMatches := tokenRe.FindStringSubmatch(message); len(failedMatches) == 3 {
				failedCode = failedMatches[2]
			}
			if replace {
				common.RegisterVerificationCodeWithKey("victim+tag@example.com", replacementCode, common.PasswordResetPurpose)
			}
			failedCodes <- failedCode
		})
		ctx, _ = gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@example.com"), nil)
		SendPasswordResetEmail(ctx)
		require.NoError(t, WaitForAccountEmails(t.Context()))
		failedCode := <-failedCodes
		require.NotEmpty(t, failedCode)
		assert.False(t, common.VerifyCodeWithKey("victim+tag@example.com", failedCode, common.PasswordResetPurpose))
		assert.Equal(t, replace, common.ConsumeCodeWithKey("victim+tag@example.com", replacementCode, common.PasswordResetPurpose))
	}

	// 7. Expired token is rejected and cleared.
	common.VerificationValidMinutes = 0
	common.RegisterVerificationCodeWithKey("victim+tag@example.com", "expired-token-value", common.PasswordResetPurpose)
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"expired-token-value"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)
}

func TestPublicEmailResponsesDoNotWaitForDelivery(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := setupManageUserTestDB(t)
	const signup, reset = "new@example.org", "existing@example.org"
	require.NoError(t, db.Create(&model.User{Username: "existing", Email: reset, Status: common.UserStatusEnabled}).Error)
	openAccountEmailFlows(t)
	t.Cleanup(func() {
		common.DeleteKey(signup, common.EmailVerificationPurpose)
		common.DeleteKey(reset, common.PasswordResetPurpose)
	})
	newSecurityMailbox(t)
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.GET("/api/reset_password", SendPasswordResetEmail)
	for _, path := range []string{"/api/verification?email=" + signup, "/api/reset_password?email=" + reset} {
		t.Run(path, func(t *testing.T) {
			delivering, release := make(chan struct{}), make(chan struct{})
			rejectSMTPDelivery(t, func(string) {
				close(delivering)
				<-release
			})
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			<-delivering
			// The handler has returned while the mail server is still blocked.
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `{"success":true,"message":""}`, rec.Body.String())
			close(release)
			require.NoError(t, WaitForAccountEmails(t.Context()))
		})
	}
}

func TestRegistrationEmailRequiresSuccessfulLookupAndSingleUseCode(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := setupManageUserTestDB(t)
	const email = "signup@example.org"
	openAccountEmailFlows(t)
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	mailbox := newSecurityMailbox(t)
	mailboxPort := common.SMTPPort
	codePattern := regexp.MustCompile(`<strong>([0-9a-f]{6})</strong>`)
	delivered := func() []string {
		mailbox.mutex.Lock()
		defer mailbox.mutex.Unlock()
		return slices.Clone(mailbox.mail[email])
	}
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.POST("/api/user/register", Register)
	request := func(address string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/verification?email="+address, nil))
		require.NoError(t, WaitForAccountEmails(t.Context()))
		return rec
	}
	const accepted = `{"success":true,"message":""}`

	model.DB = db.Session(&gorm.Session{})
	_ = model.DB.AddError(errors.New("lookup unavailable"))
	rec := request(email)
	model.DB = db
	assert.JSONEq(t, accepted, rec.Body.String())
	assert.Empty(t, delivered(), "lookup failures must not trigger delivery")

	failedCodes := make(chan string, 1)
	rejectSMTPDelivery(t, func(message string) {
		code := ""
		if match := codePattern.FindStringSubmatch(message); len(match) == 2 {
			code = match[1]
		}
		failedCodes <- code
	})
	assert.JSONEq(t, accepted, request(email).Body.String())
	failedCode := <-failedCodes
	require.NotEmpty(t, failedCode)
	assert.False(t, common.VerifyCodeWithKey(email, failedCode, common.EmailVerificationPurpose))

	common.SMTPPort = mailboxPort
	available := request(email)
	require.JSONEq(t, accepted, available.Body.String())
	require.Len(t, delivered(), 1)
	match := codePattern.FindStringSubmatch(delivered()[0])
	require.Len(t, match, 2)
	body, err := common.Marshal(model.User{Username: "signup", Password: "Test-password-123", Email: email, VerificationCode: match[1]})
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	require.Contains(t, rec.Body.String(), `"success":true`)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	assert.Contains(t, rec.Body.String(), `"message_key":"Verification code is incorrect or has expired"`)

	// The same request after registration must look identical, without issuing a new code.
	common.RegisterVerificationCodeWithKey(email, "previous", common.EmailVerificationPurpose)
	taken := request("Signup@Example.ORG")
	assert.Equal(t, available.Code, taken.Code)
	assert.Equal(t, available.Header(), taken.Header())
	assert.Equal(t, available.Body.String(), taken.Body.String())
	assert.Len(t, delivered(), 1)
	assert.True(t, common.VerifyCodeWithKey(email, "previous", common.EmailVerificationPurpose))
}

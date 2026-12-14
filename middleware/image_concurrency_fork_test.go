package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// imageConcurrencyTestServer serves both image endpoints behind the limiter.
// The handler reads the body, reserves slots for the n query parameter the way
// the relay does once the request is parsed, and, when hold is set, signals
// entered and waits for hold to be closed.
type imageConcurrencyTestServer struct {
	engine  *gin.Engine
	entered chan struct{}
	hold    chan struct{}
}

func newImageConcurrencyTestServer(limiter *service.ImageSlotLimiter, blocking bool) *imageConcurrencyTestServer {
	gin.SetMode(gin.TestMode)
	server := &imageConcurrencyTestServer{engine: gin.New()}
	if blocking {
		server.entered, server.hold = make(chan struct{}), make(chan struct{})
	}
	serve := func(c *gin.Context) {
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		n, _ := strconv.Atoi(c.DefaultQuery("n", "1"))
		// The relay reserves again on every retry of one request.
		for range 2 {
			if apiErr := service.ReserveImageSlots(c, n); apiErr != nil {
				c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
				return
			}
		}
		if server.entered != nil {
			server.entered <- struct{}{}
			<-server.hold
		}
		c.Status(http.StatusOK)
	}
	server.engine.POST("/v1/images/generations", imageConcurrencyLimit(limiter), serve)
	server.engine.POST("/v1/images/edits", imageConcurrencyLimit(limiter), serve)
	return server
}

func (s *imageConcurrencyTestServer) do(target string, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s.engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
	return recorder
}

// start runs a request that parks in the handler and returns once it holds
// its slots.
func (s *imageConcurrencyTestServer) start(target string) chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- s.do(target, "{}")
	}()
	<-s.entered
	return done
}

func imageConcurrencyErrorCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	return body.Error.Code
}

func TestImageConcurrencyLimit(t *testing.T) {
	require.NoError(t, i18n.Init())

	t.Run("rejects past the limit and admits after a release", func(t *testing.T) {
		limiter := service.NewImageSlotLimiter(2, 3, 0)
		server := newImageConcurrencyTestServer(limiter, true)

		first := server.start("/v1/images/generations")
		second := server.start("/v1/images/generations")
		assert.Equal(t, int64(2), limiter.InUse())

		rejected := server.do("/v1/images/generations", "{}")
		assert.Equal(t, http.StatusTooManyRequests, rejected.Code)
		assert.Equal(t, "5", rejected.Header().Get("Retry-After"))
		assert.Equal(t, "image_concurrency_limit_exceeded", imageConcurrencyErrorCode(t, rejected))
		assert.Equal(t, int64(2), limiter.InUse())

		close(server.hold)
		assert.Equal(t, http.StatusOK, (<-first).Code)
		assert.Equal(t, http.StatusOK, (<-second).Code)
		assert.Equal(t, int64(0), limiter.InUse())

		idle := newImageConcurrencyTestServer(limiter, false)
		assert.Equal(t, http.StatusOK, idle.do("/v1/images/generations", "{}").Code)
		assert.Equal(t, int64(0), limiter.InUse())
	})

	t.Run("an edit occupies its input slots on top of its images", func(t *testing.T) {
		limiter := service.NewImageSlotLimiter(5, 3, 0)
		server := newImageConcurrencyTestServer(limiter, true)

		edit := server.start("/v1/images/edits")
		assert.Equal(t, int64(4), limiter.InUse())
		generation := server.start("/v1/images/generations")
		assert.Equal(t, int64(5), limiter.InUse())

		assert.Equal(t, http.StatusTooManyRequests, server.do("/v1/images/generations", "{}").Code)

		close(server.hold)
		<-edit
		<-generation
		assert.Equal(t, int64(0), limiter.InUse())
	})

	t.Run("a request occupies one slot per requested image", func(t *testing.T) {
		limiter := service.NewImageSlotLimiter(6, 3, 0)
		server := newImageConcurrencyTestServer(limiter, true)

		four := server.start("/v1/images/generations?n=4")
		assert.Equal(t, int64(4), limiter.InUse())

		// Three more images do not fit beside the four in flight.
		overflow := server.do("/v1/images/generations?n=3", "{}")
		assert.Equal(t, http.StatusTooManyRequests, overflow.Code)
		assert.Equal(t, "5", overflow.Header().Get("Retry-After"))
		assert.Equal(t, "image_concurrency_limit_exceeded", imageConcurrencyErrorCode(t, overflow))
		assert.Equal(t, int64(4), limiter.InUse())

		// Seven images can never fit, so the request is refused outright.
		impossible := server.do("/v1/images/generations?n=7", "{}")
		assert.Equal(t, http.StatusBadRequest, impossible.Code)
		assert.Equal(t, "image_count_exceeds_limit", imageConcurrencyErrorCode(t, impossible))
		assert.Equal(t, int64(4), limiter.InUse())

		close(server.hold)
		<-four
		assert.Equal(t, int64(0), limiter.InUse())

		// An edit of four images needs seven slots with its input.
		idle := newImageConcurrencyTestServer(limiter, false)
		assert.Equal(t, http.StatusBadRequest, idle.do("/v1/images/edits?n=4", "{}").Code)
		assert.Equal(t, http.StatusOK, idle.do("/v1/images/edits?n=3", "{}").Code)
		assert.Equal(t, int64(0), limiter.InUse())
	})

	t.Run("caps the body of an edit only", func(t *testing.T) {
		limiter := service.NewImageSlotLimiter(20, 3, 1)
		server := newImageConcurrencyTestServer(limiter, false)
		oversized := strings.Repeat("x", 1<<20+1)

		declared := server.do("/v1/images/edits", oversized)
		assert.Equal(t, http.StatusRequestEntityTooLarge, declared.Code)
		assert.Equal(t, "image_edit_body_too_large", imageConcurrencyErrorCode(t, declared))

		undeclared := httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader(oversized))
		undeclared.ContentLength = -1
		recorder := httptest.NewRecorder()
		server.engine.ServeHTTP(recorder, undeclared)
		assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)

		assert.Equal(t, http.StatusOK, server.do("/v1/images/edits", strings.Repeat("x", 1<<20)).Code)
		assert.Equal(t, http.StatusOK, server.do("/v1/images/generations", oversized).Code)
		assert.Equal(t, int64(0), limiter.InUse())
	})

	t.Run("a zero limit admits everything", func(t *testing.T) {
		limiter := service.NewImageSlotLimiter(0, 3, 0)
		server := newImageConcurrencyTestServer(limiter, true)

		first := server.start("/v1/images/generations?n=100")
		second := server.start("/v1/images/edits?n=100")
		assert.Equal(t, int64(0), limiter.InUse())

		close(server.hold)
		assert.Equal(t, http.StatusOK, (<-first).Code)
		assert.Equal(t, http.StatusOK, (<-second).Code)
	})
}

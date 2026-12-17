package plugins_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	taskplugin "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Kling issues either one API key, sent as is, or an accessKey|secretKey pair
// that signs a short-lived JWT.
func TestKlingChannelKeyFormats(t *testing.T) {
	source, err := builtinplugins.Source("kling")
	require.NoError(t, err)
	plugin, err := jsplugin.NewRegistry().RegisterFactory(source, jsplugin.Options{Key: "kling"})
	require.NoError(t, err)

	authorization := func(t *testing.T, apiKey string) (string, error) {
		t.Helper()
		value, err := plugin.Engine.CallPath(t.Context(), "native", []string{"decodeSubmit"}, map[string]any{"model": "kling-v1", "body": map[string]any{"kind": "json", "value": map[string]any{"model_name": "kling-v1", "prompt": "a cat"}}})
		require.NoError(t, err)
		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api-singapore.klingai.com", ApiKey: apiKey, UpstreamModelName: "kling-v1"},
			OriginModelName: "kling-v1",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
		}
		adaptor := taskplugin.New(plugin)
		adaptor.Init(info)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c.Set("task_request", alibabaObject(t, value)["requestBody"])
		if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
			return "", taskErr.Error
		}
		if _, err := adaptor.BuildRequestBody(c, info); err != nil {
			return "", err
		}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		if err := adaptor.BuildRequestHeader(c, req, info); err != nil {
			return "", err
		}
		return req.Header.Get("Authorization"), nil
	}

	t.Run("a single key is sent as is", func(t *testing.T) {
		got, err := authorization(t, " single-key ")
		require.NoError(t, err)
		assert.Equal(t, "Bearer single-key", got)
	})
	t.Run("a key pair signs a token", func(t *testing.T) {
		got, err := authorization(t, "ak|sk")
		require.NoError(t, err)
		assert.Len(t, strings.Split(strings.TrimPrefix(got, "Bearer "), "."), 3)
	})
	t.Run("a malformed pair is rejected", func(t *testing.T) {
		_, err := authorization(t, "ak|sk|extra")
		assert.ErrorContains(t, err, "accessKey|secretKey")
	})
}

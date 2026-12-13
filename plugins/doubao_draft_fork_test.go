package plugins_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A draft_task reference must reach the host as an origin task on
// POST /v1/videos too, or the gateway's public id is sent to the vendor.
func TestDoubaoOpenAIVideoDeclaresDraftTasks(t *testing.T) {
	_, plugin := newDoubaoPlugin(t)
	const model = "doubao-seedance-2-0-260128"
	draft := []any{map[string]any{"type": "draft_task", "draft_task": map[string]any{"id": "task_public"}}}
	for name, body := range map[string]map[string]any{
		"json": {"kind": "json", "value": map[string]any{
			"model": model, "prompt": "a cat", "metadata": map[string]any{"content": draft}}},
		"multipart": {"kind": "multipart", "files": []any{}, "fields": map[string]any{
			"model": []any{model}, "prompt": []any{"a cat"},
			"metadata": []any{`{"content":[{"type":"draft_task","draft_task":{"id":"task_public"}}]}`}}},
	} {
		t.Run(name, func(t *testing.T) {
			value, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_video", "decodeRequest"},
				map[string]any{"model": model, "body": body})
			require.NoError(t, err)
			assert.Equal(t, []any{"task_public"}, alibabaObject(t, value)["originTaskIds"])
		})
	}
}

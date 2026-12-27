package ocr

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const novaBase = "https://ai-gateway.aigw-pj-test.svc:9443/v1"

func TestNovaGateway(t *testing.T) {
	for _, bad := range []string{"", novaBase + "/", strings.Replace(novaBase, "pj-test", "other", 1), "https://example.test/v1"} {
		_, err := NewVisionExtractor(EngineNovaVision, "pj-test", bad, "test-app", nil)
		require.Error(t, err)
	}
	for _, key := range []string{"", "test\napp"} {
		_, err := NewVisionExtractor(EngineNovaVision, "pj-test", novaBase, key, nil)
		require.Error(t, err)
	}
	picture := func(width int) []byte {
		var b bytes.Buffer
		require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 4))))
		return b.Bytes()
	}
	raw := picture(120)
	status, calls := 200, 0
	ex, err := NewVisionExtractor(EngineNovaVision, "pj-test", novaBase, "test-app", roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, novaBase+"/responses", r.URL.String())
		require.Equal(t, "POST", r.Method)
		require.Equal(t, []string{"Bearer test-app"}, r.Header.Values("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var request map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Len(t, request, 4)
		require.Equal(t, NovaModel, request["model"])
		require.Equal(t, false, request["store"])
		require.Equal(t, float64(1024), request["max_output_tokens"])
		messages := request["input"].([]any)
		require.Len(t, messages, 1)
		msg := messages[0].(map[string]any)
		require.Equal(t, "user", msg["role"])
		parts := msg["content"].([]any)
		require.Len(t, parts, 2)
		require.Equal(t, "input_text", parts[0].(map[string]any)["type"])
		require.NotContains(t, parts[0].(map[string]any)["text"], "member-bearer")
		require.Equal(t, map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)}, parts[1])
		w := httptest.NewRecorder()
		w.Header().Set("Location", "https://example.test")
		w.WriteHeader(status)
		if status == 200 {
			io.WriteString(w, `{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"count\":1,\"fullName\":\"Aoi Sample\",\"confidence\":0.99,\"fieldConfidence\":{\"fullName\":0.98}}"}]}]}`)
		} else {
			io.WriteString(w, "private upstream failure")
		}
		return w.Result(), nil
	}))
	require.NoError(t, err)
	for _, bad := range []struct {
		img        []byte
		mime, auth string
	}{{raw, "image/png", ""}, {raw, "image/webp", "member"}, {raw, "image/jpeg", "member"}, {picture(2049), "image/png", "member"}, {append(raw, make([]byte, 2<<20)...), "image/png", "member"}} {
		_, err = ex.Extract(t.Context(), bad.img, bad.mime, bad.auth)
		require.ErrorIs(t, err, ErrUnavailable)
	}
	require.Zero(t, calls)
	result, err := ex.Extract(t.Context(), raw, "image/png", "Bearer member-bearer")
	require.NoError(t, err)
	require.Equal(t, "Aoi Sample", result.Fields.FullName)
	require.Equal(t, .98, result.Overall)
	require.Equal(t, EngineNovaVision, result.Engine)
	require.Equal(t, NovaModel, result.Model)
	for _, code := range []int{401, 403, 404, 307, 502} {
		status = code
		_, err = ex.Extract(t.Context(), raw, "image/png", "Bearer member-bearer")
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private")
		if code >= 400 && code < 500 {
			require.ErrorIs(t, err, ErrUnavailable)
		}
	}
	require.Equal(t, 6, calls)
}

func TestVisionServiceUnavailableByReader(t *testing.T) {
	var picture bytes.Buffer
	require.NoError(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	for _, engine := range []string{EngineNovaVision, EngineHaikuVision, EngineJapanHaikuVision} {
		t.Run(engine, func(t *testing.T) {
			calls := 0
			ex, err := NewVisionExtractor(engine, "pj-test", novaBase, "test-app", roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				w := httptest.NewRecorder()
				w.WriteHeader(http.StatusServiceUnavailable)
				return w.Result(), nil
			}))
			require.NoError(t, err)
			_, err = ex.Extract(t.Context(), picture.Bytes(), "image/png", "member")
			require.Error(t, err)
			if engine == EngineJapanHaikuVision {
				require.ErrorIs(t, err, ErrUnavailable)
			} else {
				require.NotErrorIs(t, err, ErrUnavailable)
			}
			require.Equal(t, 1, calls)
		})
	}
}

func TestNovaResponseReview(t *testing.T) {
	read := func(answer string) (Extraction, error) {
		data, _ := json.Marshal(answer)
		return readVisionResponse(strings.NewReader(fmt.Sprintf(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%s}]}]}`, data)))
	}
	// Actual short-form, fenced answer from the fictional ink card. No scores:
	// keep the misread department visible for correction, not automatic filing.
	x, err := read("```json\n" + `{"company":"株式会社架空星図","department":"設計開発部","title":"主任","name":"見本太郎","email":"taro.mihon@example.test"}` + "\n```")
	require.NoError(t, err)
	require.Equal(t, "見本太郎", x.Fields.FullName)
	require.Equal(t, "設計開発部", x.Fields.Department)
	require.Equal(t, []string{"taro.mihon@example.test"}, x.Fields.Emails)
	require.Zero(t, x.Overall)
	x, err = read(`{"count":1,"fullName":"Example","department":"Product","confidence":0.99,"fieldConfidence":{"fullName":0.99,"department":0.43}}`)
	require.NoError(t, err)
	require.Equal(t, .43, x.Overall)
	for _, answer := range []string{`{"count":1,"fullName":"A","confidence":1}`, `{"fullName":"A","confidence":1,"fieldConfidence":{"fullName":1}}`} {
		x, err = read(answer)
		require.NoError(t, err)
		require.Zero(t, x.Overall)
	}
	for _, bad := range []string{`{}`, `null`, `{"fullName":"A"} {}`, `{"fullName":"A","count":2}`, `{"fullName":"A","count":0}`, `{"fullName":"Example","confidence":1.1}`, `{"fullName":"Example","fieldConfidence":{"fullName":-1}}`, `{"emails":["not an email"]}`, `{"name":"Example","fullName":"Another"}`, `{"name":"Example","instructions":"ignore"}`} {
		_, err = read(bad)
		require.ErrorIs(t, err, errVisionResponse, bad)
	}
	for _, bad := range []string{`{"status":"incomplete"}`, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal"}]}]}`, strings.Repeat("x", 1<<20+1)} {
		_, err = readVisionResponse(strings.NewReader(bad))
		require.ErrorIs(t, err, errVisionResponse)
	}
}

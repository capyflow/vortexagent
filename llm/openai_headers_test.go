package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestOpenAI_CustomHeaders 校验 WithHeaders 把网关强制的附加请求头带进请求，
// 同时不会覆盖适配器自己维护的 Authorization 与 Content-Type。
func TestOpenAI_CustomHeaders(t *testing.T) {
	var gotSession, gotTrace, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSession = r.Header.Get("x-opencode-session")
		gotTrace = r.Header.Get("X-Trace")
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider("test-key",
		WithBaseURL(srv.URL),
		WithHeaders(map[string]string{
			"x-opencode-session": "sess-1",
			"X-Trace":            "abc",
			"Authorization":      "Bearer wrong",
		}),
	)
	if _, err := p.Chat(context.Background(), &ChatRequest{
		Model:    "m",
		Messages: []Message{NewTextMessage(RoleUser, "hi")},
	}, nil); err != nil {
		t.Fatalf("Chat 失败: %v", err)
	}

	if gotSession != "sess-1" {
		t.Errorf("x-opencode-session = %q, 期望 sess-1", gotSession)
	}
	if gotTrace != "abc" {
		t.Errorf("X-Trace = %q, 期望 abc", gotTrace)
	}
	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization 被自定义头覆盖: %q", gotAuth)
	}
}

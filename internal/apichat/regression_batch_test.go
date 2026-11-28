// Regression batch (OWUI-parity audit, 2026-11): upload chat-linking param,
// thumb route auth/miss semantics, branch-path message view, empty-regenerate
// rejection and importer clamping of over-long turns. Prefix: TestAPI.

package apichat

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"chatgo/internal/config"
	"chatgo/internal/files"
	"chatgo/internal/store"
)

func TestAPI_FileUploadChatLinkAndThumb(t *testing.T) {
	s := apiTestStore(t)
	d := &Deps{Store: s, Files: files.New(&config.Config{DataDir: t.TempDir()}, s)}
	alice := apiTestUser(t, s, "a@x.io")
	bob := apiTestUser(t, s, "b@x.io")
	chat := apiTestChat(t, s, alice, "c")

	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	if err := mw.WriteField("chat_id", chat.ID); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, d)
	req := httptest.NewRequest("POST", "/api/files", bytes.NewReader(b.Bytes()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = req.WithContext(withUserForTest(req.Context(), alice))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: got %d %s", rec.Code, rec.Body.String())
	}
	// Chat-linked uploads land in the "upload" bucket (chat_id accepted both
	// as form field and, per api.ts, as ?chat_id= query).
	meta := decodeJSON[fileDTO](t, rec)
	if meta.Kind != store.FileKindUpload {
		t.Fatalf("kind = %q, want %q", meta.Kind, store.FileKindUpload)
	}
	row, err := s.Files.Get(t.Context(), meta.ID)
	if err != nil || row.ChatID == nil || *row.ChatID != chat.ID {
		t.Fatalf("chat not linked: %+v err=%v", row.ChatID, err)
	}

	q := httptest.NewRequest("GET", "/files/"+meta.ID+"/thumb", nil)
	q = q.WithContext(withUserForTest(q.Context(), alice))
	q.SetPathValue("id", meta.ID)
	rq := httptest.NewRecorder()
	mux.ServeHTTP(rq, q)
	// Non-image: no thumb was generated → 404 (client falls back to original).
	if rq.Code != http.StatusNotFound {
		t.Fatalf("thumb(txt): got %d", rq.Code)
	}

	// Foreign owner: same 404, no existence leak.
	fq := httptest.NewRequest("GET", "/files/"+meta.ID+"/thumb", nil)
	fq = fq.WithContext(withUserForTest(fq.Context(), bob))
	fq.SetPathValue("id", meta.ID)
	rf := httptest.NewRecorder()
	mux.ServeHTTP(rf, fq)
	if rf.Code != http.StatusNotFound {
		t.Fatalf("thumb(foreign): got %d", rf.Code)
	}
}

func TestAPI_ListMessagesViewPathFollowsBranch(t *testing.T) {
	s := apiTestStore(t)
	d := &Deps{Store: s}
	alice := apiTestUser(t, s, "a@x.io")
	c := apiTestChat(t, s, alice, "c")
	ctx := t.Context()
	add := func(role, parent, content string) string {
		m := &store.Message{ChatID: c.ID, Role: role, ParentID: parent, Content: content}
		if err := s.Messages.Append(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	u1 := add("user", "", "q")
	add("assistant", u1, "answer v1")
	a2 := add("assistant", u1, "answer v2")
	f2 := add("user", a2, "follow-up")
	if err := s.Chats.SetLeaf(ctx, c.ID, f2); err != nil {
		t.Fatal(err)
	}

	lin := decodeJSON[[]messageJSON](t, apiServe(t, d, alice, "GET", "/api/chats/"+c.ID+"/messages?limit=500", nil))
	if len(lin) != 4 {
		t.Fatalf("linear page = %d rows, want 4", len(lin))
	}
	path := decodeJSON[[]messageJSON](t, apiServe(t, d, alice, "GET", "/api/chats/"+c.ID+"/messages?limit=500&view=path", nil))
	if len(path) != 3 {
		t.Fatalf("path view = %d rows, want 3 (excludes sibling v1): %+v", len(path), path)
	}
	if path[0].Content != "q" || path[1].Content != "answer v2" || path[2].Content != "follow-up" {
		t.Fatalf("path order wrong: %s %s %s", path[0].Content, path[1].Content, path[2].Content)
	}
}

// The view=path linear fallback must NOT silently clamp to store.List's 200
// default when limit exceeds List's 500 single-page ceiling: 600 rows of
// history must come back whole. The chain root points at a missing row so
// the walk goes degenerate and the linear fallback actually runs.
func TestAPI_ListMessagesViewPathNoClamp(t *testing.T) {
	s := apiTestStore(t)
	d := &Deps{Store: s}
	alice := apiTestUser(t, s, "pv@x.io")
	c := apiTestChat(t, s, alice, "c")
	ctx := t.Context()
	var prev string
	for i := range 600 {
		parent := prev
		if i == 0 {
			parent = "ghost" // unlinked root → degenerate chain, linear fallback fires
		}
		m := &store.Message{ChatID: c.ID, Role: "user", ParentID: parent, Content: strconv.Itoa(i)}
		if err := s.Messages.Append(ctx, m); err != nil {
			t.Fatal(err)
		}
		prev = m.ID
	}
	if err := s.Chats.SetLeaf(ctx, c.ID, prev); err != nil {
		t.Fatal(err)
	}

	rec := apiServe(t, d, alice, "GET", "/api/chats/"+c.ID+"/messages?view=path&limit=1000", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("view=path: %d %s", rec.Code, rec.Body.String())
	}
	msgs := decodeJSON[[]messageJSON](t, rec)
	if len(msgs) != 600 {
		t.Fatalf("path fallback page = %d rows, want 600 (silent clamp to 200?)", len(msgs))
	}
	if msgs[0].Content != "0" || msgs[len(msgs)-1].Content != "599" {
		t.Fatalf("not chronological: %q … %q", msgs[0].Content, msgs[len(msgs)-1].Content)
	}
}

func TestAPI_RegenerateEmptyWithoutFromRejected(t *testing.T) {
	s := apiTestStore(t)
	d := &Deps{Store: s}
	alice := apiTestUser(t, s, "a@x.io")
	c := apiTestChat(t, s, alice, "c")
	// Empty chat: no anchor to fall back on → 400, nothing persisted. (The
	// anchored regen-latest flow is covered in TestAPI_RegenerateParamParse.)
	rec := apiServe(t, d, alice, "POST", "/api/chats/"+c.ID+"/regenerate", map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty regenerate: got %d %s, want 400", rec.Code, rec.Body.String())
	}
	if n, err := s.Messages.Count(t.Context(), c.ID); err != nil || n != 0 {
		t.Fatalf("empty regenerate persisted rows: n=%d err=%v", n, err)
	}
}

func TestAPI_ImportClampsOverLongTurn(t *testing.T) {
	s := apiTestStore(t)
	d := &Deps{Store: s}
	alice := apiTestUser(t, s, "a@x.io")
	// ChatGPT mapping envelope with one user turn over the 64 KiB Append
	// limit: must clamp and succeed, not 500 mid-import.
	big := strings.Repeat("é", store.MaxContentLen) // multibyte: exercises the rune-boundary clamp
	env := map[string]any{
		"id": "conv1", "title": "big", "current_node": "a1",
		"mapping": map[string]any{
			"root": map[string]any{"parent": nil, "children": []string{"u1"}, "message": map[string]any{}},
			"u1": map[string]any{"parent": "root", "children": []string{"a1"},
				"message": map[string]any{"author": map[string]any{"role": "user"},
					"content": map[string]any{"content_type": "text", "parts": []string{big}}}},
			"a1": map[string]any{"parent": "u1", "children": []string{},
				"message": map[string]any{"author": map[string]any{"role": "assistant"},
					"content": map[string]any{"content_type": "text", "parts": []string{"ok"}}}},
		},
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	rec := apiServe(t, d, alice, "POST", "/api/chats/import", raw)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: got %d %s", rec.Code, rec.Body.String())
	}
	out := decodeJSON[struct {
		Imported int      `json:"imported"`
		Messages int      `json:"messages"`
		IDs      []string `json:"ids"`
	}](t, rec)
	if out.Imported != 1 || out.Messages != 2 || len(out.IDs) != 1 {
		t.Fatalf("import summary wrong: %+v", out)
	}
	msgs, err := s.Messages.CurrentPath(t.Context(), out.IDs[0], func() string {
		c, err := s.Chats.Get(t.Context(), out.IDs[0])
		if err != nil {
			t.Fatal(err)
		}
		return c.LeafID
	}(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || len(msgs[0].Content) > store.MaxContentLen {
		t.Fatalf("clamp failed: lens=%d/%d", len(msgs[0].Content), len(msgs[1].Content))
	}
	if msgs[0].Content[len(msgs[0].Content)-len("…"):len(msgs[0].Content)] != "…" {
		t.Fatal("clamped turn missing truncation marker")
	}

}

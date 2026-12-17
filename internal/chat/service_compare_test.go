// Compare-mode (multi-model in one chat) service tests. Two backend halves:
//
//   - Model override (SendOpts.Model): one chat answers a turn from a model
//     other than its stored one. The chat row is never mutated; the admin
//     policy (enabled / cached row / min_role) applies to the override
//     exactly as it does to the stored model; the assistant row is stamped
//     with the effective model.
//
//   - Same-user siblings (Branch on a user anchor with no replacement
//     content): "answer this same user turn again" — no new user row, the
//     new assistant lands as another child of the anchored user message,
//     and the prompt runs root→user WITHOUT the sibling answer replayed.
package chat

import (
	"context"
	"strings"
	"testing"

	"chatgo/internal/providers"
	"chatgo/internal/store"
)

// setModels rewrites p1's cached catalog the way the admin models PUT does.
func setModels(t *testing.T, st *store.Store, rows ...store.ModelRow) {
	t.Helper()
	if err := st.Models.ReplaceForProvider(context.Background(), "p1", rows); err != nil {
		t.Fatal(err)
	}
}

func mrow(id string, enabled bool) store.ModelRow {
	return store.ModelRow{ModelID: id, Display: strings.ToUpper(id), ContextLen: 4096, Enabled: enabled}
}

// An override turn streams from the overridden model upstream, stamps the
// assistant row, persists the user row exactly once, and never touches the
// chat's stored model.
func TestCompareModelOverrideStreamsAndStamps(t *testing.T) {
	fc := &fakeClient{chunks: append(sayChunks("from m2"), stopChunk(1, 1))}
	svc, st, chatID := newEnv(t, fc, 4096, "")
	setModels(t, st, mrow("m1", true), mrow("m2", true))

	evs := collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "hi"},
		SendOpts{Model: &ModelRef{ProviderID: "p1", ModelID: "m2"}}))
	if last := typesOf(evs)[len(evs)-1]; last != EventDone {
		t.Fatalf("override turn ended with %s (%v)", last, typesOf(evs))
	}
	opts, _, _, _ := fc.snapshot()
	if opts.ModelID != "m2" || opts.ProviderID != "p1" {
		t.Fatalf("upstream model = %s/%s, want p1/m2", opts.ProviderID, opts.ModelID)
	}

	msgs, err := st.Messages.List(context.Background(), chatID, 500, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("messages = %+v, want exactly one user + one assistant row", msgs)
	}
	a := msgs[1]
	if a.ProviderID != "p1" || a.ModelID != "m2" {
		t.Fatalf("assistant stamp = %s/%s, want p1/m2", a.ProviderID, a.ModelID)
	}
	// The chat's stored model survives the override untouched.
	c, err := st.Chats.Get(context.Background(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.ModelID != "m1" {
		t.Fatalf("chat model after override turn = %q, want m1 (never mutated)", c.ModelID)
	}
	// The plain (non-override) stamp keeps working too.
	collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "again"}, SendOpts{}))
	msgs, _ = st.Messages.List(context.Background(), chatID, 500, "")
	if msgs[len(msgs)-1].ModelID != "m1" {
		t.Fatalf("plain turn stamp = %q, want m1", msgs[len(msgs)-1].ModelID)
	}
}

// The admin policy applies to the override: disabled → refused, vanished
// from the cache → refused, admin-gated row for a normal user → refused.
// Nothing reaches upstream in any case.
func TestCompareOverridePolicyMatchesStoredModelPolicy(t *testing.T) {
	fc := &fakeClient{chunks: append(sayChunks("nope"), stopChunk(1, 1))}
	svc, st, chatID := newEnv(t, fc, 4096, "")
	ov := &ModelRef{ProviderID: "p1", ModelID: "m2"}

	setModels(t, st, mrow("m1", true), mrow("m2", false))
	evs := collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "x"}, SendOpts{Model: ov}))
	wantModelRefused(t, fc, evs, errMsgModelDisabled, 0)

	setModels(t, st, mrow("m1", true)) // m2 vanished from the synced catalog
	evs = collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "x"}, SendOpts{Model: ov}))
	wantModelRefused(t, fc, evs, errMsgModelGone, 0)

	gated := mrow("m2", true)
	gated.MinRole = "admin"
	setModels(t, st, mrow("m1", true), gated)
	evs = collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "x"}, SendOpts{Model: ov}))
	wantModelRefused(t, fc, evs, errMsgModelRestricted, 0)

	// An admin user passes the same gated row.
	if err := st.Users.UpdateRole(context.Background(), "u1", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	evs = collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "x"}, SendOpts{Model: ov}))
	if last := typesOf(evs)[len(evs)-1]; last != EventDone {
		t.Fatalf("admin + gated override refused: %s (%v)", last, typesOf(evs))
	}
}

// The compare fan-out shape: pane 1 streams normally; panes 2..N branch from
// the SAME user anchor with no content. Each extra pane adds exactly one
// assistant row under the user message, persists no user row, and its prompt
// is the plain root→user history — the first pane's answer is not replayed.
func TestCompareSameUserSiblings(t *testing.T) {
	fc := &fakeClient{chunks: append(sayChunks("pane one"), stopChunk(1, 1))}
	svc, st, chatID := newEnv(t, fc, 4096, "")
	setModels(t, st, mrow("m1", true), mrow("m2", true))

	// Pane 1: normal send on the chat's own model.
	evs := collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "compare me"}, SendOpts{}))
	meta := evs[0].Data.(MetaData)
	if meta.UserMessageID == "" || meta.MessageID == "" {
		t.Fatalf("pane-1 meta missing ids: %+v", meta)
	}
	userID := meta.UserMessageID

	// Pane 2: branch on the USER anchor, no content, different model.
	fc.chunks = append(sayChunks("pane two"), stopChunk(2, 2))
	collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{},
		SendOpts{From: userID, Branch: true, Model: &ModelRef{ProviderID: "p1", ModelID: "m2"}}))

	msgs, err := st.Messages.List(context.Background(), chatID, 500, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("rows = %d, want 3 (user + two sibling answers, no second user row)", len(msgs))
	}
	a1, a2 := msgs[1], msgs[2]
	if a2.Role != "assistant" || a2.ParentID != userID {
		t.Fatalf("pane-2 row = %+v, want assistant under user %s", a2, userID)
	}
	if a1.ParentID != userID {
		t.Fatalf("pane-1 parent = %q, want %q (true siblings)", a1.ParentID, userID)
	}
	if a2.ModelID != "m2" || a1.ModelID != "m1" {
		t.Fatalf("stamps = %q/%q, want m1 and m2 side by side", a1.ModelID, a2.ModelID)
	}

	// The pane-2 prompt must NOT carry pane 1's answer — compare panes stay
	// independent, unlike the Continue-response replay on an assistant anchor.
	opts, _, _, _ := fc.snapshot()
	for _, m := range opts.Messages {
		if m.Role == "assistant" && m.Content == "pane one" {
			t.Fatalf("compare sibling replayed the anchor answer: %+v", opts.Messages)
		}
	}
	// ...but it DOES end at the user question.
	if n := len(opts.Messages); n == 0 || opts.Messages[n-1].Role != "user" ||
		opts.Messages[n-1].Content != "compare me" {
		t.Fatalf("compare sibling prompt must end at the user turn: %+v", opts.Messages)
	}

	// The leaf advanced onto the newest sibling; DeepestChild still re-lands
	// the branch switch from pane 1 back onto its own continuation.
	if leaf := chatLeafID(t, st, chatID); leaf != a2.ID {
		t.Fatalf("leaf = %q, want %q", leaf, a2.ID)
	}
	if leaf, err := st.Messages.DeepestChild(context.Background(), chatID, a1.ID); err != nil || leaf != a1.ID {
		t.Fatalf("DeepestChild(pane1) = %q, %v, want %q", leaf, err, a1.ID)
	}
}

// Branching on a user anchor WITH content stays the EDIT flow (a sibling
// user row is persisted) — the sameUser shortcut only claims the empty case.
func TestCompareUserAnchorWithContentStillEdits(t *testing.T) {
	fc := &fakeClient{chunks: append(sayChunks("revised"), stopChunk(1, 1))}
	svc, st, chatID := newEnv(t, fc, 4096, "")

	msgs := seed(t, st, chatID, [2]string{"user", "orig"}, [2]string{"assistant", "old"})
	collect(t, mustSend(t, svc, "u1", chatID, providers.ChatMessage{Content: "edited"},
		SendOpts{From: msgs[0].ID, Branch: true}))

	all, err := st.Messages.List(context.Background(), chatID, 500, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("rows = %d, want 4 (edit keeps its sibling user row + answer)", len(all))
	}
	if all[2].Role != "user" || all[2].Content != "edited" {
		t.Fatalf("edited user row = %+v", all[2])
	}
}

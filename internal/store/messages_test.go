// Message tree-op tests (regen audit batch): DeleteSubtree must erase the
// root plus ALL descendants across sibling branches while leaving the parent
// chain and sibling versions untouched.

package store

import (
	"context"
	"testing"
)

func TestMessagesDeleteSubtree(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	u := mustUser(t, s, "sub@example.com", RoleUser)
	c := &Chat{UserID: u.ID, Title: "c"}
	if err := s.Chats.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	add := func(role, parent, content string) *Message {
		m := &Message{ChatID: c.ID, Role: role, ParentID: parent, Content: content}
		if err := s.Messages.Append(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	//          r
	//        /   \
	//      a1    a1s (sibling version)
	//     /  \
	//  u2a   u2b
	//    |
	//   a2a
	r := add("user", "", "root prompt")
	a1 := add("assistant", r.ID, "v1")
	a1s := add("assistant", r.ID, "v1 sibling")
	u2a := add("user", a1.ID, "follow v1")
	add("user", a1.ID, "other follow")
	add("assistant", u2a.ID, "answer")

	n, err := s.Messages.DeleteSubtree(ctx, c.ID, a1.ID)
	if err != nil || n != 4 {
		t.Fatalf("DeleteSubtree = %d, %v, want 4 rows", n, err)
	}
	left, err := s.Messages.List(ctx, c.ID, 10, "")
	if err != nil || len(left) != 2 || left[0].ID != r.ID || left[1].ID != a1s.ID {
		t.Fatalf("survivors wrong: %+v (err %v)", left, err)
	}
	// FTS rows must follow the AFTER DELETE trigger.
	var fts int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH 'follow'`).Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != 0 {
		t.Errorf("FTS retains deleted rows: %d", fts)
	}
	// A leaf root deletes just itself; unknown root is ErrNotFound.
	if n, err := s.Messages.DeleteSubtree(ctx, c.ID, a1s.ID); err != nil || n != 1 {
		t.Fatalf("leaf delete = %d, %v, want 1", n, err)
	}
	if _, err := s.Messages.DeleteSubtree(ctx, c.ID, "missing"); err != ErrNotFound {
		t.Errorf("DeleteSubtree(missing) = %v, want ErrNotFound", err)
	}
}

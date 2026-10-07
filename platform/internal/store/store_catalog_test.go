package store

// A cloned character must arrive with a conversation: the client's server
// home falls back to "No channels!" when the server has no lanes, which is
// exactly the dead end this guards against.

import (
	"context"
	"testing"
)

func TestClonePublicCharacterCreatesConversation(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	owner := seedUser(t, s)
	cloneUser := seedUser(t, s)

	charID := newID()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO characters (id, user_id, name, description, content_rating, visibility, discoverable, discovery_state)
		 VALUES ($1,$2,'Nova','a test oracle','everyone','public',true,'approved')`,
		charID, owner)
	if err != nil {
		t.Fatal(err)
	}

	copy, err := s.ClonePublicCharacter(ctx, cloneUser, charID)
	if err != nil {
		t.Fatal(err)
	}

	convs, err := s.Conversations(ctx, cloneUser, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range convs {
		if c.CharacterID != nil && *c.CharacterID == copy.ID && c.UserID == cloneUser {
			found = true
		}
	}
	if !found {
		t.Fatalf("clone must create a direct conversation, got %+v", convs)
	}
}

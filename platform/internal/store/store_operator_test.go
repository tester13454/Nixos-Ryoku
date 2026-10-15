package store

import (
	"context"
	"testing"
	"time"
)

func TestOperatorRoles(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()

	for _, r := range []string{"user", "reviewer", "admin"} {
		if !ValidRole(r) {
			t.Errorf("ValidRole(%q) = false", r)
		}
	}
	if ValidRole("owner") || ValidRole("") {
		t.Error("invalid roles must fail")
	}

	u := seedUser(t, s)
	if err := s.SetRole(ctx, u, "reviewer"); err != nil {
		t.Fatalf("set role: %v", err)
	}
	got, err := s.UserByID(ctx, u)
	if err != nil || got.Role != "reviewer" {
		t.Fatalf("role = %q, %v; want reviewer", got.Role, err)
	}
	if err := s.SetRole(ctx, u, "owner"); err == nil {
		t.Fatal("invalid role must fail")
	}
	if n, err := s.CountAdmins(ctx); err != nil || n != 0 {
		t.Fatalf("admins = %d, %v; want 0", n, err)
	}
	if err := s.SetRole(ctx, u, "admin"); err != nil {
		t.Fatalf("promote admin: %v", err)
	}
	if n, err := s.CountAdmins(ctx); err != nil || n != 1 {
		t.Fatalf("admins = %d, %v; want 1", n, err)
	}
}

func TestOperatorTestTag(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	if err := s.SetTestTag(ctx, u, true); err != nil {
		t.Fatalf("tag: %v", err)
	}
	if v, err := s.IsTestAccount(ctx, u); err != nil || !v {
		t.Fatalf("is_test = %v, %v; want true", v, err)
	}
	if err := s.SetTestTag(ctx, u, false); err != nil {
		t.Fatalf("untag: %v", err)
	}
}

func TestOperatorGrantEntitlement(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	ent, err := s.GrantEntitlement(ctx, u, "style_pack:worldbuilder", 0, `{"grant":"support"}`)
	if err != nil || ent.Feature != "style_pack:worldbuilder" {
		t.Fatalf("grant = %+v, %v", ent, err)
	}
	owned, err := s.HasEntitlement(ctx, u, "style_pack:worldbuilder")
	if err != nil || !owned {
		t.Fatalf("owned = %v, %v; want true", owned, err)
	}
}

func TestOperatorWaves(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	// The suite shares one database: clear waves other tests left open.
	if open, err := s.OpenWaves(ctx); err == nil {
		for _, w := range open {
			_ = s.CancelWave(ctx, w.ID)
		}
	}
	id, err := s.OpenWave(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("open wave: %v", err)
	}
	waves, err := s.OpenWaves(ctx)
	if err != nil || len(waves) != 1 || waves[0].ID != id {
		t.Fatalf("open waves = %+v, %v", waves, err)
	}
	if err := s.CancelWave(ctx, id); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	waves, _ = s.OpenWaves(ctx)
	if len(waves) != 0 {
		t.Fatalf("waves after cancel = %d, want 0", len(waves))
	}
	if err := s.CancelWave(ctx, id); err == nil {
		t.Fatal("double cancel must fail")
	}
}

func TestOperatorMail(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	id, err := s.EnqueueMail(ctx, "a@b.c", "t", "s", "b")
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	found := func() *DeadLetter {
		rows, err := s.DeadLetters(ctx, 50)
		if err != nil {
			t.Fatalf("dead letters: %v", err)
		}
		for i := range rows {
			if rows[i].ID == id {
				return &rows[i]
			}
		}
		return nil
	}
	if found() == nil {
		t.Fatal("enqueued mail missing from dead letters")
	}
	if err := s.MarkMailFailed(ctx, id, "boom", time.Minute); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if err := s.RequeueMail(ctx, id); err != nil {
		t.Fatalf("requeue: %v", err)
	}
	if r := found(); r == nil || r.Attempts != 0 {
		t.Fatalf("after requeue = %+v, want attempts 0", r)
	}
	if err := s.RequeueMail(ctx, "00000000-0000-0000-0000-000000000000"); err == nil {
		t.Fatal("requeue missing must fail")
	}
}

func TestOperatorQuarantineAndAudit(t *testing.T) {
	s := testStore(t)
	defer s.Close()
	ctx := context.Background()
	u := seedUser(t, s)
	if err := s.CreateQuarantine(ctx, u, "sesshash", "devhash", "subhash",
		"iphash", "ua", "", "", map[string]string{}); err != nil {
		t.Fatalf("create quarantine: %v", err)
	}
	rows, err := s.PendingQuarantines(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].UserID != u {
		t.Fatalf("pending = %+v, %v", rows, err)
	}
	if err := s.ResolveQuarantine(ctx, rows[0].ID, "released",
		map[string]any{"operator": "test"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	rows, _ = s.PendingQuarantines(ctx, 10)
	if len(rows) != 0 {
		t.Fatalf("pending after resolve = %d, want 0", len(rows))
	}
	if err := s.LogEnforcement(ctx, nil, &u, "op_test", map[string]any{"x": 1}); err != nil {
		t.Fatalf("log: %v", err)
	}
	log, err := s.RecentEnforcement(ctx, u, 10)
	if err != nil || len(log) != 1 || log[0].Action != "op_test" {
		t.Fatalf("recent = %+v, %v", log, err)
	}
}

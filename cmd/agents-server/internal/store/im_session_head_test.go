package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/uptrace/bun"
)

func TestIMSessionHeadCaptions(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	p := &IMPlace{ID: NewID(), AccountID: a.ID, Name: "#general", ChannelID: "CH"}
	if _, err := st.IM.db.NewInsert().Model(p).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Session{ID: NewID(), OwnerID: a.OwnerID, Name: "Ask @U2", Origin: "im", IMKind: "thread", IMPlaceID: p.ID, IMAccountID: a.ID}
	if err := st.Sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	run := &IMRun{ID: NewID(), SessionID: s.ID, SessionGen: s.Gen, AccountID: a.ID, PlaceID: p.ID,
		Source: "peer", Original: "@assistant Ask <@U2>", Input: strings.Repeat("x", 60<<10) + "\n[A · 2026-12-20 01:01 UTC]\n[Unread attachment · data.csv]"}
	if _, err := st.IM.db.NewInsert().Model(run).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{a.OwnerID, NewID(), EveryOwner} {
		captions, err := st.Sessions.IMTitleCaptions(ctx, owner, []string{run.ID})
		if err != nil {
			t.Fatal(err)
		}
		if owner != a.OwnerID {
			if len(captions) != 0 {
				t.Fatal("foreign input")
			}
		} else if captions[run.ID] != run.Original {
			t.Fatal("caption missing")
		}
	}
	for _, name := range []string{"Helper", "Analyst"} {
		a.Name = name
		if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
			t.Fatal(err)
		}
		heads, err := st.Sessions.IMSessionHeads(ctx, a.OwnerID, []string{s.ID})
		if err != nil || len(heads) != 1 || heads[0].TitleAgent != "assistant" || heads[0].Agent != name || heads[0].TitleRunID != run.ID {
			t.Fatal(heads, err)
		}
	}
}

func TestIMPlaceLabels(t *testing.T) {
	ctx := t.Context()
	st, a := testIMAccount(t)
	ensure := func(p *IMPlace) error {
		return st.IM.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			return ensurePlace(ctx, tx, p)
		})
	}
	for _, p := range []IMPlace{
		{AccountID: a.ID, ChannelID: "C1", Name: "#old"},
		{AccountID: a.ID, ChannelID: "D1", Name: "Old", UserID: "U1", DM: true},
	} {
		if err := ensure(&p); err != nil {
			t.Fatal(err)
		}
		old := p
		sess := &Session{ID: NewID(), OwnerID: a.OwnerID, Name: "Saved topic", Origin: "im", IMKind: "thread", IMPlaceID: p.ID, IMAccountID: a.ID}
		if err := st.Sessions.Create(ctx, sess); err != nil {
			t.Fatal(err)
		}
		if p.DM {
			bad := p
			bad.UserID = "U2"
			bad.Name = "foreign"
			if err := ensure(&bad); !errors.Is(err, ErrIMAccess) {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"new", "Élodie"} {
			if !p.DM {
				name = "#" + name
			}
			p.Name = name
			if err := ensure(&p); err != nil || p.ID != old.ID || p.Name != name {
				t.Fatal(p, err)
			}
		}
		heads, err := st.Sessions.IMSessionHeads(ctx, a.OwnerID, []string{sess.ID})
		if err != nil || len(heads) != 1 || heads[0].Place != p.Name || heads[0].Name != sess.Name {
			t.Fatal(heads, err)
		}
		found, err := st.Sessions.ListPage(ctx, a.OwnerID, SessionPage{Origin: "im", Query: "éloDIE"})
		if err != nil || len(found) != 1 || found[0].ID != sess.ID {
			t.Fatal(found, err)
		}
		if err := st.Sessions.UpdateFields(ctx, sess.ID, &sess.Name, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.Sessions.Delete(ctx, sess.ID); err != nil {
			t.Fatal(err)
		}
		if count, err := st.IM.db.NewSelect().Model((*imSessionTitle)(nil)).Count(ctx); err != nil || count != 0 {
			t.Fatal(count, err)
		}
	}
}

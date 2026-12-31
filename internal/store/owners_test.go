package store

import (
	"testing"

	"clanreach/internal/models"
)

func addUsers(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.db.Exec(`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES
		(1, 'a@x.test', 'Ann', 'admin', x'01', 1), (2, 'b@x.test', 'Bob', 'member', x'02', 1), (3, 'c@x.test', 'Cat', 'member', x'03', 1)`); err != nil {
		t.Fatal(err)
	}
}

func ownerOf(t *testing.T, st *Store, id int64) int64 {
	t.Helper()
	m, err := st.AccountOwners()
	if err != nil {
		t.Fatal(err)
	}
	return m[id]
}

func TestOwnerOnMergeAndSplit(t *testing.T) {
	st := newTestStore(t)
	addUsers(t, st)
	ann, bob := st.As(1), st.As(2)
	merge := func(into int64, from ...int64) {
		t.Helper()
		var cs []int64
		for _, f := range from {
			l, err := st.ListContactsByAccountID(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range l {
				cs = append(cs, c.ID)
			}
		}
		if err := st.MergeAccountsWithOptions(MergeAccountsOptions{IntoID: into, FromIDs: from, ImportContactIDs: cs}); err != nil {
			t.Fatal(err)
		}
	}
	keep, gone := mustShop(t, ann, "K", "k@k.test"), mustShop(t, bob, "G", "g@g.test")
	merge(keep, gone)
	if ownerOf(t, st, keep) != 1 {
		t.Fatal("留下的店有负责人，不该变")
	}
	none, x, y, z := mustShop(t, st, "N", "n@n.test"), mustShop(t, st, "X", "x@x.test"), mustShop(t, bob, "Y", "y@y.test"), mustShop(t, ann, "Z", "z@z.test")
	merge(none, x, y, z)
	if ownerOf(t, st, none) != 2 {
		t.Fatal("留下的店没有负责人，要用第一家有负责人的", ownerOf(t, st, none))
	}
	id, err := ann.SplitContactToNewAccount(contactID(t, st, "y@y.test"))
	if err != nil {
		t.Fatal(err)
	}
	if ownerOf(t, st, id) != 2 || ownerOf(t, st, none) != 2 {
		t.Fatal("拆出来的店要归原来的负责人")
	}
}

func TestOwnerOnImport(t *testing.T) {
	st := newTestStore(t)
	addUsers(t, st)
	row := func(email string) ImportRowInput {
		return ImportRowInput{Email: email, StoreName: "Bloom", Website: "https://bloom.test"}
	}
	id := func(email string) int64 {
		c, err := st.GetContactByEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		return c.AccountID
	}
	// 新店归导入的人；别人再导入同一家，负责人不变。
	if _, _, err := st.As(2).ImportContacts([]ImportRowInput{row("a@bloom.test")}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.As(1).ImportContacts([]ImportRowInput{row("a@bloom.test"), row("b@bloom.test")}); err != nil {
		t.Fatal(err)
	}
	if id("a@bloom.test") != id("b@bloom.test") || ownerOf(t, st, id("b@bloom.test")) != 2 {
		t.Fatal("导入改了已有客户的负责人")
	}
	// 本来没有负责人的，再导入也还是没有。
	free := mustShop(t, st, "Free", "f@free.test")
	if _, _, err := st.As(1).ImportContacts([]ImportRowInput{{Email: "f@free.test", StoreName: "Free"}}); err != nil {
		t.Fatal(err)
	}
	if ownerOf(t, st, free) != 0 {
		t.Fatal("导入给已有客户加了负责人")
	}
	// 占位店并进没有负责人的店，负责人带过去。
	ph := mustShop(t, st.As(3), "ivy", "ivy@rose.test")
	rose, _ := st.CreateAccount(&models.Account{DisplayName: "Rose", Website: "https://rose.test", Domain: "rose.test"})
	if _, _, err := st.As(1).ImportContacts([]ImportRowInput{{Email: "ivy@rose.test", StoreName: "Rose", Website: "https://rose.test"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAccountByID(ph); err == nil || ownerOf(t, st, rose) != 3 {
		t.Fatal("占位店的负责人没带过去", ownerOf(t, st, rose))
	}
}

func TestSetAndTransferOwner(t *testing.T) {
	st := newTestStore(t)
	addUsers(t, st)
	a, b := mustShop(t, st, "A"), mustShop(t, st, "B")
	if n, err := st.SetAccountsOwner([]int64{a, b, 999}, 2); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := st.SetAccountsOwner([]int64{b}, 0); n != 1 || err != nil || ownerOf(t, st, b) != 0 {
		t.Fatal(n, err)
	}
	if c, _ := st.AccountOwnerCounts(); c[2] != 1 || len(c) != 1 {
		t.Fatal(c)
	}
	if n, err := st.TransferAccounts(2, 1); n != 1 || err != nil || ownerOf(t, st, a) != 1 {
		t.Fatal(n, err)
	}
}

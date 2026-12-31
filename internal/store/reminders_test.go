package store

import (
	"errors"
	"testing"
	"time"

	"clanreach/internal/models"
)

func mustShop(t *testing.T, st *Store, name string, emails ...string) int64 {
	t.Helper()
	id, err := st.CreateAccount(&models.Account{DisplayName: name})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: e, Score: 50}); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func mustReminder(t *testing.T, st *Store, account int64, note string) int64 {
	t.Helper()
	id, err := st.CreateReminder(Reminder{AccountID: account, Date: "2026-05-01", Note: note})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func reminderAt(t *testing.T, st *Store, id int64) int64 {
	t.Helper()
	r, err := st.GetReminder(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.AccountID
}

func contactID(t *testing.T, st *Store, email string) int64 {
	t.Helper()
	c, err := st.GetContactByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

// 店没了，提醒跟着走：合并、拆分、占位店并走都转到留下的那家，做完的也带走；删除就一起删。
func TestRemindersFollowAccount(t *testing.T) {
	st := newTestStore(t)
	into, from, part := mustShop(t, st, "Keep", "a@keep.test"), mustShop(t, st, "Gone", "a@gone.test"), mustShop(t, st, "Part", "a@part.test", "b@part.test")
	open, done, stay := mustReminder(t, st, from, "x"), mustReminder(t, st, from, "y"), mustReminder(t, st, part, "z")
	if err := st.FinishReminder(done); err != nil {
		t.Fatal(err)
	}
	err := st.MergeAccountsWithOptions(MergeAccountsOptions{IntoID: into, FromIDs: []int64{from, part}, ImportContactIDs: []int64{contactID(t, st, "a@gone.test"), contactID(t, st, "a@part.test")}})
	if err != nil {
		t.Fatal(err)
	}
	if reminderAt(t, st, open) != into || reminderAt(t, st, done) != into {
		t.Fatal("合并后提醒没转到留下的店")
	}
	if reminderAt(t, st, stay) != part {
		t.Fatal("还有联系人的店没被删，提醒不该搬走")
	}

	// 中途失败要整个退回。
	other := mustShop(t, st, "Other", "a@other.test")
	or := mustReminder(t, st, other, "o")
	if err := st.MergeAccountsWithOptions(MergeAccountsOptions{IntoID: into, FromIDs: []int64{other}, ImportContactIDs: []int64{contactID(t, st, "a@other.test"), contactID(t, st, "b@part.test")}}); err == nil {
		t.Fatal("应该失败")
	}
	if reminderAt(t, st, or) != other {
		t.Fatal("合并失败，提醒却搬走了")
	}

	newID, err := st.SplitContactToNewAccount(contactID(t, st, "a@other.test"))
	if err != nil {
		t.Fatal(err)
	}
	if reminderAt(t, st, or) != newID {
		t.Fatal("唯一的联系人拆出去，提醒没跟着走")
	}

	ph := mustShop(t, st, "ivy", "ivy@bloom.test")
	pr := mustReminder(t, st, ph, "p")
	target, err := st.CreateAccount(&models.Account{DisplayName: "Bloom", Website: "https://bloom.test", Domain: "bloom.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportContactRow(ImportRowInput{Email: "ivy@bloom.test", StoreName: "Bloom", Website: "https://bloom.test"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := reminderAt(t, st, pr); got != target {
		t.Fatalf("占位店并走，提醒在 %d，要在 %d", got, target)
	}

	if _, err := st.DeleteAccounts([]int64{into}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetReminder(open); err == nil {
		t.Fatal("店删了，提醒还在")
	}
}

func TestReminderChanges(t *testing.T) {
	st := newTestStore(t)
	for _, q := range []string{
		`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (1, 'a@x.test', 'Ann', 'admin', x'01', 1), (2, 'b@x.test', 'Bob', 'member', x'02', 1)`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	shop := mustShop(t, st, "S")
	ann := st.As(1)
	id, err := ann.CreateReminder(Reminder{AccountID: shop, UserID: 2, Date: "2026-05-02", Time: "09:30", Note: "n"})
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := ann.CreateReminder(Reminder{AccountID: shop, UserID: 1, Date: "2026-05-01", Note: "m"})
	count := func(f ReminderFilter) int {
		t.Helper()
		n, err := st.CountReminders(f)
		if err != nil {
			t.Fatal(err)
		}
		l, err := st.ListReminders(f)
		if err != nil || len(l) != n {
			t.Fatal("数和列对不上", n, len(l), err)
		}
		return n
	}
	if count(ReminderFilter{UserID: 2}) != 1 || count(ReminderFilter{AssignedBy: 1}) != 1 || count(ReminderFilter{DueBy: "2026-05-01"}) != 1 || count(ReminderFilter{DisabledUser: true}) != 0 {
		t.Fatal("筛选不对")
	}
	// 停用后提醒还在，能找到，能转走。
	if _, err := st.db.Exec(`UPDATE users SET status = 'disabled' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if count(ReminderFilter{DisabledUser: true}) != 1 {
		t.Fatal("停用后找不到他的提醒")
	}
	if n, err := st.TransferReminders(2, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if err := ann.FinishReminder(id); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{ann.FinishReminder(id), st.DeleteReminder(id), st.UpdateReminder(Reminder{ID: id, Date: "2026-06-01", Note: "q"})} {
		if !errors.Is(err, ErrReminderDone) {
			t.Fatal("做完的还能再改", err)
		}
	}
	if c, _ := st.OpenReminderCounts(); c[1] != 1 {
		t.Fatal(c)
	}
	// 账号真的被删掉时提醒也不丢，算没有人的。
	if _, err := st.db.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if r, err := st.GetReminder(mine); err != nil || r.UserID != 0 || count(ReminderFilter{DisabledUser: true}) != 1 {
		t.Fatal(r, err)
	}
}

func TestReminderDue(t *testing.T) {
	now := time.Date(2026, 5, 1, 9, 30, 0, 0, time.UTC)
	for _, x := range []struct {
		d, c string
		want bool
	}{{"2026-04-30", "23:00", true}, {"2026-05-01", "", true}, {"2026-05-01", "09:30", true}, {"2026-05-01", "09:31", false}, {"2026-05-02", "", false}} {
		if (Reminder{Date: x.d, Time: x.c}).Due(now) != x.want {
			t.Error(x)
		}
	}
}

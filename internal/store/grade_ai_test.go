package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
)

func TestGradeFromScores(t *testing.T) {
	for _, c := range []struct {
		fit, worth int
		want       string
	}{{10, 10, "A"}, {7, 7, "A"}, {8, 6, "A"}, {7, 6, "B"}, {5, 5, "B"}, {5, 4, "C"}, {2, 2, "C"}, {2, 1, "D"}, {1, 1, "D"}} {
		if g := GradeFromScores(c.fit, c.worth); g != c.want {
			t.Fatalf("%d/%d → %s，应为 %s", c.fit, c.worth, g, c.want)
		}
	}
}

// 旧数据、脚本导表、旧版本里手动改的评级，都不认识 grade_ai，要算手动。
func TestGradeWrittenOutsideCountsAsManual(t *testing.T) {
	s := newTestStore(t)
	id, err := s.CreateAccount(&models.Account{DisplayName: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.QueueGradeOne(id)
	j, _, _ := s.ClaimGradeJob(time.Now())
	if ok, err := s.FinishGrade(j, "B"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if g := s.AccountGradeInfo(id); !g.AI {
		t.Fatalf("%+v", g)
	}
	_, _ = s.db.Exec(`UPDATE accounts SET grade = 'C' WHERE id = ?`, id)
	if g := s.AccountGradeInfo(id); g.Grade != "C" || g.AI {
		t.Fatalf("%+v", g)
	}
	if _, err := s.db.Exec(`DELETE FROM accounts WHERE id = ?`, id); err != nil {
		t.Fatalf("有评级任务的店也要能删：%v", err)
	}
	if s.GradeJob(id).Status != "" {
		t.Fatal("店删了，任务也要跟着删")
	}
}

// 评的过程中脚本直接写了评级，自动流程也不能盖掉。
func TestAutoGradeNeverOverwritesGradeWrittenMeanwhile(t *testing.T) {
	s := newTestStore(t)
	id, _ := s.CreateAccount(&models.Account{DisplayName: "Race"})
	_, _ = s.QueueFillAndGrade(true, false)
	j, ok, err := s.ClaimGradeJob(time.Now())
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	_, _ = s.db.Exec(`UPDATE accounts SET grade = 'C' WHERE id = ?`, id)
	if saved, err := s.FinishGrade(j, "A"); saved || err != nil {
		t.Fatal(saved, err)
	}
	if g := s.AccountGradeInfo(id); g.Grade != "C" || g.AI {
		t.Fatalf("%+v", g)
	}
}

package store

import (
	"fmt"
	"strings"
	"testing"

	"clanreach/internal/models"
)

func TestReplyByCountryAndPredictor(t *testing.T) {
	s := newTestStore(t)
	cid, _ := s.CreateCampaign("C", "S", "<p>b</p>", false, "manual")
	add := func(email, country string, replied bool) {
		_ = s.UpsertCustomer(&models.Customer{Email: email, Country: country})
		_ = s.AddRecipient(cid, email, "", "tok-"+email)
		st := "sent"
		if replied {
			st = "replied"
		}
		_, _ = s.db.Exec(`UPDATE recipients SET status = ? WHERE email = ?`, st, email)
	}
	for i := 0; i < 20; i++ {
		add(fmt.Sprintf("it%d@shop-it-%d.it", i, i), "Italy", i < 8)
		add(fmt.Sprintf("de%d@shop-de-%d.de", i, i), "Germany", false)
	}
	byC, _, err := s.ReplyByCountryAndType([]int64{cid})
	if err != nil || len(byC) != 2 {
		t.Fatalf("%v %v", byC, err)
	}
	p, err := s.NewReplyPredictor(strings.ToLower)
	if err != nil || p.Samples != 40 {
		t.Fatalf("samples %v %v", p, err)
	}
	if p.Score("x@new.it", "Italy", strings.ToLower) <= p.Score("y@new.de", "Germany", strings.ToLower) {
		t.Fatal("Italy should score higher")
	}
}

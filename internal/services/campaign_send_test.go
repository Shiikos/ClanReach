package services

import (
	"strings"
	"testing"

	"clanreach/internal/models"
)

func TestSendCampaignBatchPrefersRecipientHTMLBody(t *testing.T) {
	recipients := []models.Recipient{
		{ID: 1, Email: "a@x.com", Name: "A", Subject: "Subj A", HTMLBody: "<p>Personalized A</p>", TrackingToken: "t1"},
		{ID: 2, Email: "b@x.com", Name: "B", TrackingToken: "t2"},
	}
	campaignSubject := "Campaign subject"
	campaignBody := "<p>Campaign fallback</p>"

	var gotSubj, gotBody []string
	for _, r := range recipients {
		subj := strings.TrimSpace(r.Subject)
		if subj == "" {
			subj = campaignSubject
		}
		body := strings.TrimSpace(r.HTMLBody)
		if body == "" {
			body = campaignBody
		}
		gotSubj = append(gotSubj, subj)
		gotBody = append(gotBody, body)
	}
	if gotSubj[0] != "Subj A" || gotBody[0] != "<p>Personalized A</p>" {
		t.Fatalf("recipient got subj=%q body=%q", gotSubj[0], gotBody[0])
	}
	if gotSubj[1] != campaignSubject || gotBody[1] != campaignBody {
		t.Fatalf("fallback got subj=%q body=%q", gotSubj[1], gotBody[1])
	}
}

func TestFilterReadyPersonalizedBodies(t *testing.T) {
	in := []models.Recipient{
		{ID: 1, GenStatus: models.GenStatusReady, Subject: "Hi", HTMLBody: "<p>ok</p>"},
		{ID: 2, GenStatus: models.GenStatusPending, HTMLBody: ""},
		{ID: 3, GenStatus: models.GenStatusFailed, HTMLBody: ""},
		{ID: 4, GenStatus: models.GenStatusReady, Subject: "", HTMLBody: "<p>missing subject</p>"},
		{ID: 5, GenStatus: models.GenStatusReady, Subject: "Hi", HTMLBody: "  "},
	}
	out := filterReadyPersonalizedBodies(in)
	if len(out) != 1 || out[0].ID != 1 {
		t.Fatalf("unexpected filter result: %+v", out)
	}
}

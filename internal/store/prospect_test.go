package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestDiscoveryJobAndProspectLeadCRUD(t *testing.T) {
	st := newCustomerTestStore(t)

	jobID, err := st.CreateDiscoveryJob("USA", "Texas", 10, 7, 7)
	if err != nil {
		t.Fatal(err)
	}

	leadID, err := st.CreateProspectLead(&models.ProspectLead{
		JobID:           jobID,
		StoreName:       "Test Jewelers",
		Website:         "https://testjewelers.com",
		Domain:          "testjewelers.com",
		DiscoverySource: "places",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.UpdateProspectLeadScores(leadID, 8, 7, 7.5, "good fit", `{}`, "pending_review"); err != nil {
		t.Fatal(err)
	}

	lead, err := st.GetProspectLead(leadID)
	if err != nil {
		t.Fatal(err)
	}
	if lead.Status != "pending_review" || lead.FitScore != 8 {
		t.Fatalf("unexpected lead: %+v", lead)
	}

	leads, err := st.ListProspectLeads("pending_review", 0)
	if err != nil || len(leads) == 0 {
		t.Fatalf("list pending: %v len=%d", err, len(leads))
	}

	if err := st.UpdateProspectLeadStatus(leadID, "rejected", nil); err != nil {
		t.Fatal(err)
	}
	rejected, _ := st.ListProspectLeads("pending_review", 0)
	for _, l := range rejected {
		if l.ID == leadID {
			t.Fatal("rejected lead should not be pending")
		}
	}
}

func TestCountProspectLeadsByJobAndStatus(t *testing.T) {
	st := newCustomerTestStore(t)
	jobID, err := st.CreateDiscoveryJob("USA", "Texas", 10, 7, 7)
	if err != nil {
		t.Fatal(err)
	}

	domains := []string{"shop-a.com", "shop-b.com", "shop-c.com", "shop-d.com"}
	statuses := []string{"pending_review", "below_threshold", "below_threshold", "failed"}
	for i, status := range statuses {
		id, err := st.CreateProspectLead(&models.ProspectLead{
			JobID: jobID, StoreName: "Shop", Domain: domains[i],
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateProspectLeadScores(id, 5, 5, 5, "", `{}`, status); err != nil {
			t.Fatal(err)
		}
	}

	pending, err := st.CountProspectLeadsByJobAndStatus(jobID, "pending_review")
	if err != nil || pending != 1 {
		t.Fatalf("pending_review: got %d err=%v", pending, err)
	}
	below, err := st.CountProspectLeadsByJobAndStatus(jobID, "below_threshold")
	if err != nil || below != 2 {
		t.Fatalf("below_threshold: got %d err=%v", below, err)
	}
	failed, err := st.CountProspectLeadsByJobAndStatus(jobID, "failed")
	if err != nil || failed != 1 {
		t.Fatalf("failed: got %d err=%v", failed, err)
	}
}

func TestProspectLeadNotImportedUntilApproved(t *testing.T) {
	st := newCustomerTestStore(t)
	jobID, _ := st.CreateDiscoveryJob("UK", "London", 5, 7, 7)
	_, err := st.CreateProspectLead(&models.ProspectLead{
		JobID: jobID, StoreName: "Shop", Domain: "shop-uk.com", Email: "buyer@shop-uk.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.GetCustomerByEmail("buyer@shop-uk.com")
	if err == nil {
		t.Fatal("prospect should not be in contacts before approval")
	}
}

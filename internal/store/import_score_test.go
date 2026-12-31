package store

import "testing"

func TestImportContactsScoreQueueNewWithoutScore(t *testing.T) {
	st := newCustomerTestStore(t)

	report, queue, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "new@shop.com", StoreName: "Shop"},
	})
	if err != nil {
		t.Fatalf("ImportContacts: %v", err)
	}
	if report.Imported != 1 {
		t.Fatalf("expected 1 imported, got %+v", report)
	}
	if len(queue) != 1 {
		t.Fatalf("expected 1 queued for scoring, got %v", queue)
	}
	c, err := st.GetCustomerByEmail("new@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if queue[0] != c.ID {
		t.Fatalf("queue id %d != contact %d", queue[0], c.ID)
	}
}

func TestImportContactsScoreQueueSkipsExcelScore(t *testing.T) {
	st := newCustomerTestStore(t)

	_, queue, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "scored@shop.com", StoreName: "Shop", ScoreSet: true, ScoreValue: 90},
	})
	if err != nil {
		t.Fatalf("ImportContacts: %v", err)
	}
	if len(queue) != 0 {
		t.Fatalf("expected empty score queue when Excel score set, got %v", queue)
	}
	c, err := st.GetCustomerByEmail("scored@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if c.Score != 90 {
		t.Fatalf("expected score 90, got %d", c.Score)
	}
}

func TestImportContactsScoreQueueSkipsUpdates(t *testing.T) {
	st := newCustomerTestStore(t)

	_, queue1, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "upd@shop.com", StoreName: "Shop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(queue1) != 1 {
		t.Fatalf("first import should queue, got %v", queue1)
	}

	_, queue2, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "upd@shop.com", ManagerName: "Bob"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(queue2) != 0 {
		t.Fatalf("update should not queue scoring, got %v", queue2)
	}
}

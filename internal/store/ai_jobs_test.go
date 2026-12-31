package store

import (
	"testing"

	"clanreach/internal/models"
)

// #8：生成参数存在数据库里，重启后能找到还没生成完的活动。
func TestUnfinishedAIJobsSurviveRestart(t *testing.T) {
	st := newTestStore(t)
	id, err := st.CreateCampaign("AI", "s", "<p>x</p>", false, models.CampaignSourceAIPersonalized)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipientForAI(id, "a@example.com", "A", "https://a.example.com", "t1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAIPersonalizedJob(AIPersonalizedJob{CampaignID: id, CampaignBrief: "卖点", EmailStyle: "warm"}); err != nil {
		t.Fatal(err)
	}

	jobs, err := st.ListUnfinishedAIPersonalizedJobs()
	if err != nil || len(jobs) != 1 || jobs[0].CampaignBrief != "卖点" || jobs[0].EmailStyle != "warm" {
		t.Fatalf("应找到 1 个未完成任务并带回参数: %+v %v", jobs, err)
	}

	list, _ := st.ListRecipients(id)
	if err := st.UpdateRecipientGeneratedContent(list[0].ID, "subj", "<p>b</p>", models.GenStatusReady); err != nil {
		t.Fatal(err)
	}
	jobs, _ = st.ListUnfinishedAIPersonalizedJobs()
	if len(jobs) != 0 {
		t.Fatalf("全部生成完后不应再出现: %+v", jobs)
	}
}

func TestOrphanedPendingGenerationsMarkedFailed(t *testing.T) {
	st := newTestStore(t)
	id, _ := st.CreateCampaign("AI", "s", "<p>x</p>", false, models.CampaignSourceAIPersonalized)
	_ = st.AddRecipientForAI(id, "a@example.com", "A", "https://a.example.com", "t1")

	n, err := st.FailOrphanedPendingGenerations()
	if err != nil || n != 1 {
		t.Fatalf("没有生成参数的待生成收件人应标为失败: n=%d err=%v", n, err)
	}
	list, _ := st.ListRecipients(id)
	if list[0].GenStatus != models.GenStatusFailed {
		t.Fatalf("gen_status = %q", list[0].GenStatus)
	}
}

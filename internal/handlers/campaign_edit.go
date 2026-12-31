package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// 「改这一轮」：和「开始新一轮」第 1、3 步一样的写法和 AI 帮手，外加草稿里改名单。
// 发送时间和跟进信不在这里改，在这一轮的详情页里改。

type editPersonView struct {
	store.EditPerson
	CC []models.CCPerson `json:"cc"`
}

func emptyEditorHTML(s string) bool {
	t := strings.TrimSpace(s)
	return t == "" || t == "<p><br></p>"
}

func (h *Handler) editCampaignData(c *gin.Context, campaign *models.CampaignWithStats, form gin.H) gin.H {
	id := campaign.ID
	isAI := campaign.Source == models.CampaignSourceAIPersonalized
	purpose, audience, _ := h.store.GetCampaignPurpose(id)

	people, _ := h.store.EditPeople(id)
	views := make([]editPersonView, 0, len(people))
	for i, p := range people {
		v := editPersonView{EditPerson: p, CC: []models.CCPerson{}}
		// 发出的按当时实际的 TO / 抄送；没发的照客户库里现在的设置算，和发信时一样。
		// 名单太长时只算前 300 家，够预览用。
		if i < 300 {
			to, cc := p.SentTo, models.Recipient{CC: p.SentCC}.CCList()
			if to == "" && !wasSent(p.Status) {
				if t, c2, err := h.store.MailPlan(p.Email); err == nil && t != "" {
					to, cc = t, c2
				}
			}
			if to != "" && !strings.EqualFold(to, p.Email) {
				v.Email = to
				if n := h.store.ContactNameForEmail(to); n != "" {
					v.Name = n
				}
			}
			for _, e := range cc {
				if !strings.EqualFold(e, v.Email) {
					v.CC = append(v.CC, models.CCPerson{Email: e, Name: h.store.ContactNameForEmail(e)})
				}
			}
		}
		views = append(views, v)
	}
	peopleJSON, _ := json.Marshal(views)

	dealerSubj, dealerHTML, dealerOK := h.store.DealerVersion(id)
	ab, _ := h.store.GetABVersion(id)
	pendingN := 0
	for _, p := range people {
		if p.Status == "pending" {
			pendingN++
		}
	}

	data := gin.H{
		"Title":         "改这一轮 - " + campaign.Name,
		"Campaign":      campaign,
		"Name":          campaign.Name,
		"Subject":       campaign.Subject,
		"HTMLBody":      services.ExtractBodyHTML(campaign.HTMLBody),
		"Purpose":       purpose,
		"Audience":      audience,
		"IsAI":          isAI,
		"IsDraft":       campaign.Status == "draft",
		"PeopleJSON":    string(peopleJSON),
		"PeopleN":       len(people),
		"PendingN":      pendingN,
		"DealerOn":      dealerOK && !isAI,
		"SubjectDealer": dealerSubj,
		"HTMLDealer":    services.ExtractBodyHTML(dealerHTML),
		"ABEnabled":     ab.Enabled,
		"ABWinner":      ab.Winner,
		"SubjectB":      ab.SubjectB,
		"HTMLBodyB":     services.ExtractBodyHTML(ab.BodyB),
		"ABWaitHours":   ab.WaitHours,
		"CanStartAB": !ab.Enabled && !isAI && campaign.Status == "draft" && campaign.Stats.Sent == 0 &&
			campaign.ScheduleMode != models.ScheduleModeSTO,
	}
	data["Attachments"], _ = h.store.ListCampaignAttachments(id)
	for k, v := range form {
		data[k] = v
	}
	return h.withWizardExtras(c, data)
}

// EditCampaignForm：GET /campaigns/:id/edit
func (h *Handler) EditCampaignForm(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的活动 ID")
		return
	}
	campaign, err := h.store.GetCampaignWithStats(id)
	if err != nil {
		c.String(http.StatusNotFound, "活动不存在")
		return
	}
	if campaign.Status == "sending" {
		c.String(http.StatusBadRequest, "活动正在发送中，无法编辑")
		return
	}
	h.page(c, http.StatusOK, "edit_campaign.html", h.editCampaignData(c, campaign, nil))
}

// UpdateCampaign：POST /campaigns/:id，保存「改这一轮」。
func (h *Handler) UpdateCampaign(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的活动 ID")
		return
	}
	campaign, err := h.store.GetCampaignWithStats(id)
	if err != nil {
		c.String(http.StatusNotFound, "活动不存在")
		return
	}
	isAI := campaign.Source == models.CampaignSourceAIPersonalized

	name := strings.TrimSpace(c.PostForm("name"))
	subject := strings.TrimSpace(c.PostForm("subject"))
	htmlBody := c.PostForm("html_body")
	autoFollowup := c.PostForm("auto_followup") == "on"
	purpose := strings.TrimSpace(c.PostForm("purpose"))
	audience := strings.TrimSpace(c.PostForm("audience"))
	subjectDealer := strings.TrimSpace(c.PostForm("subject_dealer"))
	htmlDealer := c.PostForm("html_body_dealer")
	subjectB := strings.TrimSpace(c.PostForm("subject_b"))
	htmlB := c.PostForm("html_body_b")
	abWait, _ := strconv.Atoi(c.PostForm("ab_wait_hours"))

	fail := func(msg string) {
		form := gin.H{"Error": msg, "Name": name, "Purpose": purpose, "Audience": audience}
		if !isAI {
			form["Subject"], form["HTMLBody"] = subject, htmlBody
			form["SubjectDealer"], form["HTMLDealer"] = subjectDealer, htmlDealer
			form["DealerOn"] = !emptyEditorHTML(htmlDealer)
			form["SubjectB"], form["HTMLBodyB"] = subjectB, htmlB
		}
		h.page(c, http.StatusBadRequest, "edit_campaign.html", h.editCampaignData(c, campaign, form))
	}

	if campaign.Status == "sending" {
		fail("这一轮正在发送，等发完再改")
		return
	}
	if name == "" {
		fail("给这一轮起个名字")
		return
	}

	ab, _ := h.store.GetABVersion(id)
	abWant := !isAI && c.PostForm("ab_enabled") == "on"
	dealerOn := !isAI && !emptyEditorHTML(htmlDealer)

	if isAI {
		// AI 逐个写的轮次每封信都不一样，这里只改名字、由头和对象。
		subject, htmlBody = campaign.Subject, campaign.HTMLBody
	} else {
		if subject == "" || emptyEditorHTML(htmlBody) {
			fail("主题和正文都要写")
			return
		}
		if dealerOn && (ab.Enabled || abWant) {
			fail("老客户版和 A/B 测试不能一起用，先去掉老客户版的正文")
			return
		}
		if ab.Enabled || abWant {
			if subjectB == "" || emptyEditorHTML(htmlB) {
				fail("B 版的主题和正文都要写")
				return
			}
		}
		if abWant && !ab.Enabled {
			if campaign.Status != "draft" || campaign.Stats.Sent > 0 {
				fail("已经发过的轮次不能再开 A/B 测试")
				return
			}
			if campaign.ScheduleMode == models.ScheduleModeSTO {
				fail("A/B 测试不能和「按对方习惯时间」一起用")
				return
			}
			if campaign.Stats.Pending < store.ABTestMinRecipients {
				fail(fmt.Sprintf("A/B 测试至少要 %d 位收件人，现在只有 %d 位", store.ABTestMinRecipients, campaign.Stats.Pending))
				return
			}
		}
		htmlBody = services.WrapEmailHTML(htmlBody)
	}

	// 附件先改：它要是有问题，信的内容也先不动。
	if c.PostForm("attachments_shown") != "" {
		if err := h.mine(c).SetCampaignAttachments(id, attachmentIDs(c)); err != nil {
			_, msg := attachErr(err)
			fail(msg)
			return
		}
		defer h.CleanAttachments()
	}
	if err := h.store.UpdateCampaign(id, name, subject, htmlBody, autoFollowup); err != nil {
		c.String(http.StatusInternalServerError, "保存失败: %v", err)
		return
	}
	_ = h.store.SetCampaignPurpose(id, purpose, audience)

	if !isAI {
		_, _, hadDealer := h.store.DealerVersion(id)
		if dealerOn {
			if subjectDealer == "" {
				subjectDealer = subject
			}
			dealers, _ := h.store.DealerEmailSet()
			n, err := h.store.SetUnsentDealerVersion(id, dealers, subjectDealer, services.WrapEmailHTML(htmlDealer))
			if err != nil {
				c.String(http.StatusInternalServerError, "保存老客户版失败: %v", err)
				return
			}
			_ = h.store.AddSystemLog("info", "campaign", fmt.Sprintf("活动 #%d「%s」改了老客户版，%d 家还没发的老客户会收这一版", id, name, n))
		} else if hadDealer && !ab.Enabled {
			_ = h.store.ClearUnsentDealerVersion(id)
		}

		bodyB := ""
		switch {
		case ab.Enabled:
			bodyB = services.WrapEmailHTML(htmlB)
			if err := h.store.UpdateABVersion(id, subjectB, bodyB); err != nil {
				c.String(http.StatusInternalServerError, "保存 B 版失败: %v", err)
				return
			}
		case abWant:
			bodyB = services.WrapEmailHTML(htmlB)
			a, b, hold, err := h.store.SetupABTest(id, subjectB, bodyB, abWait)
			if err != nil {
				fail("开 A/B 测试失败：" + err.Error())
				return
			}
			_ = h.store.AddSystemLog("info", "abtest", fmt.Sprintf("活动 #%d「%s」开启 A/B 测试：A 版 %d 人、B 版 %d 人先发，其余 %d 人等结果", id, name, a, b, hold))
		}
		// 还一封都没发时，按新的正文重新认一下用了哪句钩子。
		if campaign.Stats.Sent == 0 {
			offers := h.offerLibrary()
			offerB := ""
			if bodyB != "" {
				offerB = services.DetectOffer(bodyB, offers)
			}
			_ = h.store.SetRecipientOffers(id, services.DetectOffer(htmlBody, offers), offerB)
		}
	}

	c.Redirect(http.StatusSeeOther, fmt.Sprintf("/campaigns/%d", id))
}

// AddCampaignRecipients：POST /api/campaigns/:id/recipients，往草稿里加人（上传表格、粘贴邮箱）。
func (h *Handler) AddCampaignRecipients(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	campaign, err := h.store.GetCampaign(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这一轮不存在"})
		return
	}
	if campaign.Status != "draft" {
		c.JSON(http.StatusBadRequest, gin.H{"error": store.ErrRoundNotDraft.Error()})
		return
	}
	if campaign.Source == models.CampaignSourceAIPersonalized {
		c.JSON(http.StatusBadRequest, gin.H{"error": "AI 逐个写的轮次不能再加人，要加就开新一轮"})
		return
	}
	if ab, _ := h.store.GetABVersion(id); ab.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "开了 A/B 测试的轮次不能再加人，分组已经定好了"})
		return
	}
	contacts, _, err := h.loadCampaignContacts(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	existing, err := h.store.CampaignEmailSet(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	added, dup := 0, 0
	for _, contact := range contacts {
		key := strings.ToLower(strings.TrimSpace(contact.Email))
		if existing[key] {
			dup++
			continue
		}
		if err := h.store.AddRecipient(id, contact.Email, contact.ManagerName, services.NewTrackingToken()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "添加收件人失败: " + err.Error()})
			return
		}
		_ = h.mine(c).UpsertCustomer(&models.Customer{
			Email: contact.Email, StoreName: contact.StoreName, Website: contact.Website, ManagerName: contact.ManagerName,
			Address: contact.Address, State: contact.State, ZipCode: contact.ZipCode, Country: contact.Country,
		})
		h.saveStoreRoles(contact)
		existing[key] = true
		added++
	}
	// 这一轮有老客户版时，新加进来的老客户也收老客户版。
	if subj, body, ok := h.store.DealerVersion(id); ok {
		dealers, _ := h.store.DealerEmailSet()
		_, _ = h.store.SetUnsentDealerVersion(id, dealers, subj, body)
	}
	if added > 0 {
		_ = h.store.SetRecipientOffers(id, services.DetectOffer(campaign.HTMLBody, h.offerLibrary()), "")
		_ = h.store.AddSystemLog("info", "campaign", fmt.Sprintf("活动 #%d「%s」加了 %d 位收件人", id, campaign.Name, added))
	}
	msg := fmt.Sprintf("加了 %d 家", added)
	if dup > 0 {
		msg += fmt.Sprintf("，%d 个本来就在这一轮里，没重复加", dup)
	}
	c.JSON(http.StatusOK, gin.H{"message": msg, "added": added, "duplicates": dup})
}

// RemoveCampaignRecipient：DELETE /api/campaigns/:id/recipients/:rid，从草稿里去掉一个人。
func (h *Handler) RemoveCampaignRecipient(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	rid, _ := strconv.ParseInt(c.Param("rid"), 10, 64)
	err := h.store.RemoveDraftRecipient(id, rid)
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"message": "已从这一轮去掉"})
	case errors.Is(err, store.ErrRoundNotDraft):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": "这个人已经不在名单里，或者信已经发出"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// wasSent 这一行是不是已经发出过。
func wasSent(status string) bool {
	switch status {
	case "sent", "read", "replied", "bounced":
		return true
	}
	return false
}

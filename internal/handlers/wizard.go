package handlers

import (
	"clanreach/internal/models"
	"fmt"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

const offerLibraryKey = "offer_library"

// offerLibrary 读设置里的报价诱饵库，没设置过用默认的三条。
func (h *Handler) offerLibrary() []services.Offer {
	text, err := h.store.GetSetting(offerLibraryKey)
	if err != nil || text == "" {
		text = services.DefaultOfferLibrary
	}
	return services.ParseOffers(text)
}

func (h *Handler) offerLibraryText() string {
	text, err := h.store.GetSetting(offerLibraryKey)
	if err != nil || text == "" {
		return services.DefaultOfferLibrary
	}
	return text
}

// offerViews 是诱饵库加上每条的回复率，按回复率从高到低排（没发过的排后面）。
func (h *Handler) offerViews() []gin.H {
	stats, _ := h.store.OfferStats()
	var out []gin.H
	for _, o := range h.offerLibrary() {
		st := stats[o.Name]
		rate := ""
		if st.Sent > 0 {
			rate = fmt.Sprintf("%.0f%%", float64(st.Replied)*100/float64(st.Sent))
		}
		out = append(out, gin.H{"Name": o.Name, "Text": o.Text, "Sent": st.Sent, "Replied": st.Replied, "ReplyRate": rate,
			"rateVal": func() float64 {
				if st.Sent == 0 {
					return -1
				}
				return float64(st.Replied) / float64(st.Sent)
			}()})
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j]["rateVal"].(float64) > out[j-1]["rateVal"].(float64); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// withWizardExtras 给新建活动向导补上诱饵库和采购季提醒。
func (h *Handler) withWizardExtras(c *gin.Context, data gin.H) gin.H {
	data["Offers"] = h.offerViews()
	if c.Request.Method == http.MethodPost { // 表单有错重新显示，传好的附件还在
		data["Attachments"] = h.postedAttachments(c)
	}
	data["Season"] = services.SeasonTip(time.Now())
	if cs, err := h.store.ListCampaigns(); err == nil {
		var recent []gin.H
		for _, c := range cs {
			if c.Source == models.CampaignSourceAIPersonalized || strings.TrimSpace(c.Subject) == "" {
				continue
			}
			recent = append(recent, gin.H{"ID": c.ID, "Name": c.Name, "Subject": c.Subject})
			if len(recent) == 8 {
				break
			}
		}
		data["RecentRounds"] = recent
	}
	if rs, err := h.mySettings(c); err == nil {
		from := rs.SMTPFrom
		if rs.SenderName != "" {
			from = rs.SenderName + " · " + from
		}
		data["SenderLine"] = from
		data["SMTPReady"] = rs.SMTPHost != "" && rs.SMTPFrom != ""
		data["AIReady"] = rs.AIKey() != ""
	}
	if q, err := h.mine(c).MySendQuota(); err == nil && q.Limited() {
		data["Quota"] = gin.H{"left": q.Left(), "today": q.Today, "limit": q.Limit, "day": q.WarmupDay, "start": services.WarmupStart, "step": services.WarmupStep}
	}
	return data
}

func ratePct(a, b int) string {
	if b == 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", float64(a)*100/float64(b))
}

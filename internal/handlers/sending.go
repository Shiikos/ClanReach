package handlers

import (
	"errors"
	"net/http"
	"strings"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// mine 返回以当前登录的人的身份工作的 Store：新建的数据归他，只看得到他收到的回信。
func (h *Handler) mine(c *gin.Context) *store.Store {
	if u := currentUser(c); u != nil {
		return h.store.As(u.ID)
	}
	return h.store
}

// mySettings 是系统设置加上当前登录的人自己的邮箱、姓名和签名。
func (h *Handler) mySettings(c *gin.Context) (*store.RuntimeSettings, error) {
	return h.mine(c).ResolveSettings(h.cfg)
}

var (
	errNeedPublicURL = errors.New("群发的信必须带退订链接，要先填公网地址。请管理员到「设置 › 公网地址和发送速度」填好")
	errNeedAddress   = errors.New("群发的信必须写明寄件地址。请管理员到「设置 › 退订和寄件地址」填好")
)

// checkSend 看这些设置能不能给 n 个人发信。一次发给一个以上的人就算群发，要有退订链接和寄件地址。
func checkSend(rs *store.RuntimeSettings, n int) error {
	if rs.SMTPHost == "" || rs.SMTPFrom == "" {
		return store.ErrNoMailbox
	}
	if n <= 1 || rs.TrialOn { // 试用模式的信到不了客户那里
		return nil
	}
	if services.IsLocalBaseURL(rs.BaseURL) {
		return errNeedPublicURL
	}
	if rs.PostalAddress == "" {
		return errNeedAddress
	}
	return nil
}

// SendOptions 取一轮的发信设置：总是用负责人自己的邮箱，手动发、定时发和自动跟进都一样。
func (h *Handler) SendOptions(campaignID int64) (services.SendOptions, error) {
	st, err := h.store.CampaignSender(campaignID)
	if err != nil {
		return services.SendOptions{}, err
	}
	rs, err := st.ResolveSettings(h.cfg)
	if err != nil {
		return services.SendOptions{}, err
	}
	n, err := h.store.CountRecipients(campaignID)
	if err != nil {
		return services.SendOptions{}, err
	}
	if err := checkSend(rs, n); err != nil {
		return services.SendOptions{}, err
	}
	mailer := MailerFromSettings(rs)
	mailer.Counter = st // 按负责人的邮箱计数，受每天的上限限制
	return services.SendOptions{Mailer: mailer, BaseURL: rs.BaseURL, IntervalMs: rs.SendIntervalMs}, nil
}

func (h *Handler) maySend(campaignID int64) error {
	_, err := h.store.CampaignSender(campaignID)
	return err
}

// unsubscribeURL 是这封信的退订链接；公网地址还没填时是空的。
func unsubscribeURL(rs *store.RuntimeSettings, token string) string {
	if token == "" || services.IsLocalBaseURL(rs.BaseURL) {
		return ""
	}
	return strings.TrimRight(rs.BaseURL, "/") + "/u/" + token
}

// PollMailboxes 列出要收信的邮箱，每个启用中的人一个。
func (h *Handler) PollMailboxes() ([]services.PollMailbox, error) {
	list, err := h.store.ActiveMailboxes()
	if err != nil {
		return nil, err
	}
	var out []services.PollMailbox
	for _, m := range list {
		if !m.CanRead() {
			continue
		}
		st := h.store.As(m.UserID)
		rs, err := st.ResolveSettings(h.cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, services.PollMailbox{UserID: m.UserID, Account: m.From, Key: m.IMAPHost + "|" + m.IMAPUser, Store: st, Open: IMAPMailboxFromSettings(rs).Open})
	}
	return out, nil
}

// sendStatus 把发信前的检查错误换成 HTTP 状态码。
func sendStatus(err error) int {
	for _, e := range []error{store.ErrNoMailbox, store.ErrOwnerDisabled, errNeedPublicURL, errNeedAddress} {
		if errors.Is(err, e) {
			return http.StatusBadRequest
		}
	}
	return http.StatusInternalServerError
}

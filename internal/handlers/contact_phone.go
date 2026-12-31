package handlers

import (
	"errors"
	"strings"

	"clanreach/internal/services"
)

// phoneInput 是表单里「国家区号 + 号码」的一个框。
type phoneInput struct {
	Field   string // phone / whatsapp
	Label   string
	Hint    string
	Code    string // 区号，不带 +；认不出时为空，显示「选国家」
	Country string // 中文国家名
	Local   string // 不带区号的号码
}

// contactNumbers 是联系人表单里的号码：平时电话和 WhatsApp 是同一个，只有真的不一样才分开。
type contactNumbers struct {
	Phone    phoneInput
	WhatsApp phoneInput
	Separate bool
}

func (h *Handler) newPhoneInput(field, label, raw, country string) phoneInput {
	in := phoneInput{Field: field, Label: label, Hint: "可以不填", Local: strings.TrimSpace(raw)}
	if digitsOnly(raw) == "" {
		if c := services.DialCountryFor("", country); c != nil {
			in.Code, in.Country = c.Code, c.Name
		}
		return in
	}
	code := h.callDialCode(raw, country)
	if c := services.DialCountryFor(code, country); code != "" && c != nil {
		in.Code, in.Country = code, c.Name
		if services.IsIntlNumber(raw) {
			in.Local = services.NationalNumber(raw, code)
		}
	}
	return in
}

func (h *Handler) newContactNumbers(phone, whatsapp, country string) contactNumbers {
	n := contactNumbers{
		Phone:    h.newPhoneInput("phone", "电话", phone, country),
		WhatsApp: h.newPhoneInput("whatsapp", "WhatsApp", whatsapp, country),
	}
	if strings.TrimSpace(whatsapp) != "" {
		wa := services.WhatsAppURL(whatsapp, country)
		n.Separate = wa == "" || wa != services.WhatsAppURL(phone, country)
	}
	return n
}

var errPhoneIncomplete = errors.New("号码位数不对，检查一下国家和号码")

// contactNumber 把表单里的号码和选的区号变成要存的写法：区号跟店铺国家一致就原样存，
// 不一致才存成 +区号号码。code 为空（没选）也原样存。
func contactNumber(raw, code, country string) (string, error) {
	raw, code = strings.TrimSpace(raw), digitsOnly(code)
	if digitsOnly(raw) == "" || code == "" || services.IsIntlNumber(raw) {
		return raw, nil
	}
	if !services.DialCodeValid(code) {
		return "", errors.New("区号不对：+" + code)
	}
	if code == services.GuessDialCode(raw, country) {
		return raw, nil
	}
	n := services.DialNumber(raw, code)
	if n == "" {
		return "", errPhoneIncomplete
	}
	return n, nil
}

// forgetDialCode 表单里选了区号，以前打电话时给同一个号码记的区号就作废，以表单为准。
func (h *Handler) forgetDialCode(raw, code string) {
	d := strings.TrimLeft(digitsOnly(raw), "0")
	if d == "" || digitsOnly(code) == "" {
		return
	}
	if v, _ := h.store.GetSetting(keyDialCodePrefix + d); v != "" {
		_ = h.store.SetSetting(keyDialCodePrefix+d, "")
	}
}

package masking

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Field-name catalogues for JSON content masking. Bare names such as "name" are
// only treated as personal data inside an object that describes a person.
type contentKey struct {
	compact string
	tokens  []string
}

func contentSet(values ...string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

var contentPersonRoles = contentSet(
	"stakeholderlist", "applicant", "insured", "insurant", "policyholder", "beneficiary", "benefited", "member",
	"customer", "contact", "proposer", "claimant", "payee", "payer", "payman",
	"patient", "recipient", "guardian", "operator", "owner", "holder", "reviewer",
	"auditor", "handler", "entrust", "self", "oneself", "real", "legalperson", "agent",
)

var contentPhoneKeys = contentSet(
	"phone", "phonenumber", "mobile", "phoneno", "mobileno", "mobilephone", "telephone", "tel", "cellphone",
	"contactphone", "customerphone", "memberphone", "applicantphone", "insuredphone",
	"手机号", "手机号码", "联系电话", "手机",
)

var contentNameKeys = contentSet(
	"姓名", "投保人姓名", "被保人姓名", "被保险人姓名", "持卡人姓名", "真实姓名",
	"realname", "fullname", "customername", "customernm", "accountname", "accountnm",
	"membername", "contactname", "applicantname", "insuredname", "insurednames", "beneficiaryname",
	"paymanname", "selfname", "insurantname", "legalpersonname", "policyholdername", "holdername",
	"patientname", "claimantname", "payeename", "recipientname", "guardianname", "operatorname",
	"ownername", "reviewername", "auditorname", "handlername", "refundname", "oneselfname",
	"formusername", "entrustname",
)

var contentIDKeys = contentSet(
	"idcard", "idcardno", "idnumber", "idno", "identitycard", "identityno", "certifid", "certifno",
	"certno", "credentialno", "certificateno", "certificateid", "sfz", "zjhm", "credno",
	"身份证", "身份证号", "身份证号码", "证件号", "证件号码", "legalpersonidcard", "paymanidcard",
	"applicantidcard", "insuredidcard",
)

var contentBankKeys = contentSet(
	"bankcard", "bankcardno", "bankcardnumber", "bankaccount", "bankaccountno", "bankaccountnumber",
	"debitcardno", "debitcardnumber", "creditcardno", "creditcardnumber", "settlementcardno",
	"paycardno", "paycardnumber", "banknum", "yhk", "银行卡号", "银行账号",
)

var contentExcludedKeys = contentSet(
	"requestid", "traceid", "spanid", "pspanid", "orderid", "policyid", "recordid", "businessid", "userid",
	"id", "memberid", "applicantid", "insuredmembid", "applicantmemberid", "insuredmemberid", "widgetid",
	"phoneprefix", "phonearea", "phonecountry", "phonecode",
	"servicename", "methodname", "filename", "eventname", "skuname", "classname", "appname",
)

func analyzeContentKey(key string) contentKey {
	runes := []rune(strings.TrimSpace(key))
	var tokens []string
	var token []rune
	flush := func() {
		if len(token) > 0 {
			tokens = append(tokens, strings.ToLower(string(token)))
			token = token[:0]
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(token) > 0 && unicode.IsUpper(r) {
			previous := runes[i-1]
			if unicode.IsLower(previous) || unicode.IsDigit(previous) ||
				(unicode.IsUpper(previous) && i+1 < len(runes) && unicode.IsLower(runes[i+1])) {
				flush()
			}
		}
		token = append(token, r)
	}
	flush()
	return contentKey{compact: strings.Join(tokens, ""), tokens: tokens}
}

func contentPersonSuffix(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	last := tokens[len(tokens)-1]
	if contentPersonRoles[last] {
		return true
	}
	if len(tokens) > 1 {
		previous := tokens[len(tokens)-2]
		return last == "person" && previous == "legal" || last == "man" && previous == "pay" || last == "holder" && previous == "policy"
	}
	return false
}

func isContentPerson(parent string) bool {
	info := analyzeContentKey(parent)
	// A corporate applicant is a business entity, not an individual applicant.
	if info.compact == "companyapplicant" {
		return false
	}
	if contentPersonRoles[info.compact] || contentPersonSuffix(info.tokens) {
		return true
	}
	// Arrays commonly use holders, beneficiaries or business-prefixed plurals.
	if len(info.tokens) > 0 {
		tokens := append([]string(nil), info.tokens...)
		last := &tokens[len(tokens)-1]
		if strings.HasSuffix(*last, "ies") {
			*last = strings.TrimSuffix(*last, "ies") + "y"
		} else {
			*last = strings.TrimSuffix(*last, "s")
		}
		return contentPersonSuffix(tokens)
	}
	return false
}

func contentIndexedName(key string) bool {
	const prefix = "insuredname"
	if !strings.HasPrefix(key, prefix) || len(key) == len(prefix) {
		return false
	}
	for _, r := range key[len(prefix):] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func contentExactKind(key string) string {
	switch {
	case contentPhoneKeys[key]:
		return "phone"
	case contentNameKeys[key] || contentIndexedName(key):
		return "name"
	case contentIDKeys[key]:
		return "id_card"
	case contentBankKeys[key]:
		return "bank_card"
	}
	return ""
}

func semanticKind(key, parent string) string {
	info := analyzeContentKey(key)
	if kind := contentExactKind(info.compact); kind != "" {
		return kind
	}
	switch info.compact {
	case "name", "names", "nm":
		if isContentPerson(parent) {
			return "name"
		}
	case "cardno", "cardnumber", "cardnum":
		if isContentPerson(parent) {
			return "id_card"
		}
	}
	// A finite role catalogue supports conventional unsegmented aliases too.
	// Do not infer arbitrary business-prefix words from all-lowercase strings.
	for role := range contentPersonRoles {
		if strings.HasPrefix(info.compact, role) {
			suffix := strings.TrimPrefix(info.compact, role)
			switch suffix {
			case "name", "names", "nm", "fullname":
				return "name"
			}
			if kind := contentExactKind(suffix); kind == "phone" || kind == "id_card" {
				return kind
			}
		}
	}
	return contentTerminalKind(info.tokens)
}

// Match terminal words, never arbitrary *name, *card or *phone substrings.
func contentTerminalKind(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	end := len(tokens)
	last := tokens[end-1]
	if len(last) > 0 && last[0] >= 0x80 {
		return contentExactKind(last)
	}
	if last == "name" || last == "names" || last == "nm" || last == "fullname" {
		end--
		if end > 0 && tokens[end-1] == "full" {
			end--
		}
		if contentPersonSuffix(tokens[:end]) {
			return "name"
		}
		return ""
	}
	numberSuffix := last == "no" || last == "number" || last == "num"
	if numberSuffix {
		end--
		if end == 0 {
			return ""
		}
		last = tokens[end-1]
	}
	switch last {
	case "phone", "mobile", "tel", "telephone", "cellphone", "phoneno", "mobileno", "mobilephone":
		return "phone"
	case "idcard", "identitycard", "identityno", "idno", "idnumber", "certno", "certifno", "certificateno", "certifid", "certificateid", "credno", "sfz", "zjhm":
		return "id_card"
	case "identity", "cert", "certif", "certificate", "cred":
		if numberSuffix {
			return "id_card"
		}
	case "bankcard", "bankaccount":
		return "bank_card"
	case "id":
		if numberSuffix || end > 1 && (tokens[end-2] == "certificate" || tokens[end-2] == "certif") {
			return "id_card"
		}
	case "card":
		if end > 1 {
			switch tokens[end-2] {
			case "id", "identity":
				return "id_card"
			case "bank", "debit", "credit", "settlement", "pay":
				return "bank_card"
			}
		}
	case "account":
		if end > 1 && tokens[end-2] == "bank" {
			return "bank_card"
		}
	}
	return ""
}

func contentExcludedField(info contentKey) bool {
	if contentExcludedKeys[info.compact] {
		return true
	}
	tokens := info.tokens
	if len(tokens) < 2 {
		return false
	}
	last := tokens[len(tokens)-1]
	base := tokens[:len(tokens)-1]
	if last == "id" {
		switch base[len(base)-1] {
		case "request", "trace", "span", "pspan", "order", "policy", "record", "business", "user", "member", "widget":
			return true
		}
	}
	switch last {
	case "count", "status", "type", "code", "prefix", "area", "country", "hash", "length", "size", "valid", "verified", "enabled":
		if last == "code" && (base[len(base)-1] == "country" || base[len(base)-1] == "area") {
			base = base[:len(base)-1]
		}
		return semanticKind(strings.Join(base, "_"), "") != ""
	}
	return false
}

func contentExcludedScalar(key string, value any) bool {
	if !contentExcludedField(analyzeContentKey(key)) {
		return false
	}
	switch v := value.(type) {
	case json.Number, bool:
		return true
	case string:
		// Only atomic metadata is exempt; embedded JSON or prose still recurses.
		for _, r := range v {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == '*') {
				return false
			}
		}
		return true
	}
	return false
}

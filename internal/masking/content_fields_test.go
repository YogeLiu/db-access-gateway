package masking

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func assertContentJSON(t *testing.T, input, expected any) ContentResult {
	t.Helper()
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ApplyContent(context.Background(), string(encoded))
	if err != nil || result.FullyHidden {
		t.Fatalf("content failed: result=%+v err=%v", result, err)
	}
	var got any
	if err := json.Unmarshal([]byte(result.MaskedSample), &got); err != nil {
		t.Fatal(err)
	}
	wantBytes, _ := json.Marshal(expected)
	var want any
	if err := json.Unmarshal(wantBytes, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %s; want %s", result.MaskedSample, wantBytes)
	}
	return result
}

func TestContentFieldAliases(t *testing.T) {
	cases := []struct {
		kind, value, masked string
		keys                []string
	}{
		{"name", "张小明", "张*明", []string{
			"fullname", "customer_nm", "account_name", "contact_name", "insuredNames", "insuredName12",
			"beneficiaryName", "payManName", "self_name", "insurant_name", "legalPersonName", "holderName",
			"patientName", "claimantName", "payeeName", "recipientName", "guardianName", "operatorName",
			"ownerName", "reviewerName", "auditorName", "handlerName", "refundName", "oneselfName",
			"form_user_name", "entrust_name", "agentname",
			"crm_holder_name", "business.legalPerson.fullName", "CRM-PAY-MAN-NM", "crmApplicantFullName",
			"crm_被保险人姓名", "真实姓名", "持卡人姓名", "姓名",
		}},
		{"phone", "13800001234", "138****1234", []string{
			"phoneNo", "mobile_no", "mobilePhone", "tel", "cellphone", "customerPhone", "crm_customer_mobile_no",
			"crmTelephoneNumber", "CRM_PHONE_NUM", "crm-phone", "业务.联系电话", "手机号", "手机号码",
			"holderphone", "paymanmobile", "agenttelephone",
		}},
		{"id_card", "110105194912310020", "1101****0020", []string{
			"idno", "id_no", "identityCard", "identity_no", "certif_id", "certif_no", "certificate_id",
			"sfz", "zjhm", "credno", "legal_person_id_card", "paymanidcard", "crmHolderIDCardNo",
			"crm.customer.certificate.number", "CRM_CERTIF_ID", "crm_id_no", "crm_idnumber", "crm_cred_no",
			"crm_identity_no", "crm_cert_num", "crm-sfz", "crm_身份证号码", "身份证号", "证件号码",
		}},
		{"bank_card", "6222020000001234567", "622202****4567", []string{
			"bankCard", "bankCardNo", "bank_account_number", "bank_account", "debitCardNo", "creditCardNumber",
			"settlement_card_no", "payCardNumber", "banknum", "yhk", "银行账号", "银行卡号",
			"crm-bank-card-number", "crmBankAccountNo", "crmDebitCardNum", "crm_credit_card", "crm_pay_card_no",
			"crm_bankcard_num", "crm_settlement_card_number", "业务.银行卡号",
		}},
	}
	for _, tc := range cases {
		for _, key := range tc.keys {
			t.Run(tc.kind+"/"+key, func(t *testing.T) {
				result := assertContentJSON(t, map[string]any{key: tc.value}, map[string]any{key: tc.masked})
				var counts map[string]int
				b, _ := json.Marshal(result.Matches)
				if err := json.Unmarshal(b, &counts); err != nil || counts[tc.kind] != 1 {
					t.Fatalf("incorrect matches: %s err=%v", b, err)
				}
			})
		}
	}
}

func TestContentPersonContexts(t *testing.T) {
	roles := []string{"applicant", "insured", "insurant", "policyholder", "beneficiary", "member", "customer", "contact", "proposer", "claimant", "payee", "payer", "payman", "patient", "recipient", "guardian", "operator", "owner", "holder", "reviewer", "auditor", "handler", "entrust", "self", "oneself", "real", "legalperson", "agent", "pay_man", "legal_person", "crm_holder", "crmPayMan", "crmLegalPerson", "crm_legal_persons", "crm_beneficiaries", "holders"}
	for _, role := range roles {
		variants := []string{role, strings.ToUpper(role)}
		if role == "crmPayMan" || role == "crmLegalPerson" {
			// Uppercasing removes the only word boundaries; do not guess them.
			variants = variants[:1]
		}
		for _, key := range variants {
			t.Run(key, func(t *testing.T) {
				assertContentJSON(t,
					map[string]any{key: []any{map[string]any{"name": "张小明", "cardNo": json.Number("123456789012"), "nm": "李四", "phone": ""}}},
					map[string]any{key: []any{map[string]any{"name": "张*明", "cardNo": "1234****9012", "nm": "*四", "phone": ""}}})
			})
		}
	}
}

func TestContentFieldBoundaries(t *testing.T) {
	unmodified := map[string]any{
		"product":           map[string]any{"name": "合成产品", "cardNo": "AB12345678901"},
		"company":           map[string]any{"name": "合成公司"},
		"company_applicant": map[string]any{"name": "合成公司"},
		"CRMPAYMAN":         map[string]any{"name": "普通名称"}, "channel": map[string]any{"name": "渠道名称"},
		"skuName": "产品名称", "crmProductName": "产品名称", "name": "普通名称", "microphone": "AB12345678901",
		"crmholdername": "张小明", "crmidentityno": "AB12345678901", "claimantNameSuffix": "张小明",
		"insuredName1X": "张小明", "holderNameCode": "13800001234", "cardType": "120001", "idType": "0",
		"phoneCountryCode": "86", "phoneType": "13800001234", "customerMobileNoStatus": "13800001234",
		"phoneprefix": "13800001234", "crm_request_id": "13800001234", "userId": "110105194912310020",
		"crm_bank_card_no_count": "13800001234", "cardNo": "AB12345678901", "id": json.Number("13800001234"),
		"certificateType": "120001", "requestId": "110105194912310020",
	}
	result := assertContentJSON(t, unmodified, unmodified)
	if result.Matches != (ContentMatches{}) {
		t.Fatalf("unexpected matches: %+v", result.Matches)
	}
}

func TestContentScalarExemptionsStillScanPayloads(t *testing.T) {
	assertContentJSON(t,
		map[string]any{
			"requestId":              map[string]any{"agent": map[string]any{"name": "张小明", "idno": "110105194912310020"}},
			"phoneType":              []any{map[string]any{"mobile": "13800001234"}},
			"crm_holder_name_status": `{"holder":{"name":"张小明"}}`,
			"userId":                 "联系电话：13800001234", "phonePrefix": "phone 13800001234",
		},
		map[string]any{
			"requestId":              map[string]any{"agent": map[string]any{"name": "张*明", "idno": "1101****0020"}},
			"phoneType":              []any{map[string]any{"mobile": "138****1234"}},
			"crm_holder_name_status": `{"holder":{"name":"张*明"}}`,
			"userId":                 "联系电话：138****1234", "phonePrefix": "phone 138****1234",
		})
}

func TestContentAddedRulesEmptyInvalidAndNestedJSON(t *testing.T) {
	assertContentJSON(t,
		map[string]any{
			"crmMobileNo": "", "tel": nil, "certifId": json.Number("123456789012"),
			"customer_phone": false, "bankCardNo": true, "bankAccount": nil, "sfz": map[string]any{"x": "secret"},
			"crm_holder": `{"name":"张小明","card_number":"AB12345678901"}`,
		},
		map[string]any{
			"crmMobileNo": "", "tel": nil, "certifId": "1234****9012",
			"customer_phone": "******", "bankCardNo": "******", "bankAccount": nil, "sfz": "******",
			"crm_holder": `{"card_number":"AB12****8901","name":"张*明"}`,
		})
}

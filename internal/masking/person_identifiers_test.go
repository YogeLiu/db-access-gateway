package masking

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestPersonJSONFixtures(t *testing.T) {
	for _, name := range []string{"business-person-roles", "carrier-holder"} {
		t.Run(name, func(t *testing.T) {
			input, err := os.ReadFile("testdata/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			expected, err := os.ReadFile("testdata/" + name + ".expected.json")
			if err != nil {
				t.Fatal(err)
			}
			result, err := ApplyContent(context.Background(), string(input))
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal([]byte(result.MaskedSample), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(expected, &want); err != nil {
				t.Fatal(err)
			}
			if result.FullyHidden || !reflect.DeepEqual(got, want) {
				t.Fatalf("fixture mismatch: %s", name)
			}
		})
	}
}

func TestPersonIdentifierVariants(t *testing.T) {
	cases := []struct{ input, want string }{
		{`{"HOLDER":{"NAME":"张三","CARD_NO":123456789012}}`, `{"HOLDER":{"CARD_NO":"1234****9012","NAME":"*三"}}`},
		{`{"PAY_MAN":{"name":"张小明"},"payer":[{"name":"李四"}],"agent":{"name":"欧阳小明"}}`, `{"PAY_MAN":{"name":"张*明"},"agent":{"name":"欧*明"},"payer":[{"name":"*四"}]}`},
		{`{"id_no":123456789012,"idno":"AB12345678901"}`, `{"id_no":"1234****9012","idno":"AB12****8901"}`},
		{`{"holder":{"cardNo":null,"name":null},"agent":{"idno":"","name":""}}`, `{"agent":{"idno":"******","name":"******"},"holder":{"cardNo":null,"name":null}}`},
		{`{"holder":{"cardNo":{"nested":"sensitive"}},"payer":{"idno":true}}`, `{"holder":{"cardNo":"******"},"payer":{"idno":"******"}}`},
		{`{"product":{"name":"合成产品","cardNo":"AB12345678901"},"company":{"name":"合成公司"}}`, `{"company":{"name":"合成公司"},"product":{"cardNo":"AB12345678901","name":"合成产品"}}`},
	}
	for _, tc := range cases {
		got, err := ApplyContent(context.Background(), tc.input)
		if err != nil || got.MaskedSample != tc.want {
			t.Errorf("input=%s got=%+v err=%v want=%s", tc.input, got, err, tc.want)
		}
	}
}

func TestStakeholderIdentifierAliases(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		matches ContentMatches
	}{
		{
			name:    "stakeholder array",
			input:   `{"stakeholderList":[{"name":"甲乙","phoneNumber":"13800138000","credentialNo":"AB12345678901","birthday":"2000-01-02","roleType":1},{"name":"甲乙丙","phoneNumber":"13900139000","credentialNo":"CD12345678901","birthday":"2001-02-03","roleType":2}]}`,
			want:    `{"stakeholderList":[{"birthday":"2000-01-02","credentialNo":"AB12****8901","name":"*乙","phoneNumber":"138****8000","roleType":1},{"birthday":"2001-02-03","credentialNo":"CD12****8901","name":"甲*丙","phoneNumber":"139****9000","roleType":2}]}`,
			matches: ContentMatches{Name: 2, Phone: 2, IDCard: 2},
		},
		{
			name:    "uppercase underscore variants",
			input:   `{"STAKEHOLDER_LIST":[{"NAME":"甲乙丙","PHONE_NUMBER":"office-line","CREDENTIAL_NO":"AB12345678901","BIRTHDAY":"2000-01-02","ROLE_TYPE":1}]}`,
			want:    `{"STAKEHOLDER_LIST":[{"BIRTHDAY":"2000-01-02","CREDENTIAL_NO":"AB12****8901","NAME":"甲*丙","PHONE_NUMBER":"off****line","ROLE_TYPE":1}]}`,
			matches: ContentMatches{Name: 1, Phone: 1, IDCard: 1},
		},
		{
			name:    "nonstandard scalar aliases",
			input:   `{"phoneNumber":"office-line","credentialNo":"AB12345678901","PHONE_NUMBER":12345678,"CREDENTIAL_NO":123456789012}`,
			want:    `{"CREDENTIAL_NO":"1234****9012","PHONE_NUMBER":"123****5678","credentialNo":"AB12****8901","phoneNumber":"off****line"}`,
			matches: ContentMatches{Phone: 2, IDCard: 2},
		},
		{
			name:    "empty phone and null credential",
			input:   `{"stakeholderList":[{"name":"甲乙","phoneNumber":"","credentialNo":null,"birthday":"2000-01-02","roleType":1}]}`,
			want:    `{"stakeholderList":[{"birthday":"2000-01-02","credentialNo":null,"name":"*乙","phoneNumber":"","roleType":1}]}`,
			matches: ContentMatches{Name: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyContent(context.Background(), tc.input)
			if err != nil || got.FullyHidden || got.MaskedSample != tc.want || got.Matches != tc.matches {
				t.Errorf("got=%+v err=%v want=%s matches=%+v", got, err, tc.want, tc.matches)
			}
		})
	}
}

func TestCarrierPersonStructures(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		matches ContentMatches
	}{
		{
			name:    "nested benefited objects",
			input:   `{"request":{"applyInfo":{"insured":[{"name":"甲乙丙","benefited":{"name":"甲乙","cardNo":"AB12345678901","product":{"name":"合成产品"}}},{"benefited":{"name":"甲乙丙","cardNo":"CD12345678901","birthday":"2000-01-02"}}]}}}`,
			want:    `{"request":{"applyInfo":{"insured":[{"name":"甲*丙","benefited":{"name":"*乙","cardNo":"AB12****8901","product":{"name":"合成产品"}}},{"benefited":{"name":"甲*丙","cardNo":"CD12****8901","birthday":"2000-01-02"}}]}}}`,
			matches: ContentMatches{Name: 3, IDCard: 2},
		},
		{
			name:    "policy response persons",
			input:   `{"response":{"result_content":{"policyList":[{"name":"甲乙","credentialNo":"AB12345678901","phoneNumber":"13800138000","productName":"合成产品"},{"name":"甲乙丙","credentialNo":"CD12345678901","birthday":"2000-01-02","company":{"name":"合成公司"}}]}}}`,
			want:    `{"response":{"result_content":{"policyList":[{"name":"*乙","credentialNo":"AB12****8901","phoneNumber":"138****8000","productName":"合成产品"},{"name":"甲*丙","credentialNo":"CD12****8901","birthday":"2000-01-02","company":{"name":"合成公司"}}]}}}`,
			matches: ContentMatches{Name: 2, IDCard: 2, Phone: 1},
		},
		{
			name:    "JSON encoded policy result",
			input:   `{"result_content":"{\"policyList\":[{\"credentialNo\":\"AB12345678901\",\"name\":\"甲乙丙\"}]}"}`,
			want:    `{"result_content":"{\"policyList\":[{\"credentialNo\":\"AB12****8901\",\"name\":\"甲*丙\"}]}"}`,
			matches: ContentMatches{Name: 1, IDCard: 1},
		},
		{
			name:    "normalized keys and null credential",
			input:   `{"POLICY_LIST":[{"NAME":"甲乙","CREDENTIAL_NO":null}],"BENEFITED":{"NAME":"甲乙丙","CARD_NO":"AB12345678901"}}`,
			want:    `{"POLICY_LIST":[{"NAME":"*乙","CREDENTIAL_NO":null}],"BENEFITED":{"NAME":"甲*丙","CARD_NO":"AB12****8901"}}`,
			matches: ContentMatches{Name: 2, IDCard: 1},
		},
		{
			name:    "mixed person and business entries",
			input:   `{"policyList":[{"name":"甲乙","credentialNo":"AB12345678901"},{"name":"合成保单","policyNo":"POLICY-001","credentialType":"01"}],"product":{"name":"合成产品"},"company":{"name":"合成公司"}}`,
			want:    `{"policyList":[{"name":"*乙","credentialNo":"AB12****8901"},{"name":"合成保单","policyNo":"POLICY-001","credentialType":"01"}],"product":{"name":"合成产品"},"company":{"name":"合成公司"}}`,
			matches: ContentMatches{Name: 1, IDCard: 1},
		},
		{
			name:    "no inference from unrelated parent or nested credential",
			input:   `{"policy":{"name":"合成保单","credentialNo":"AB12345678901"},"policyList":[{"name":"合成产品","insured":{"name":"甲乙","credentialNo":"CD12345678901"}}]}`,
			want:    `{"policy":{"name":"合成保单","credentialNo":"AB12****8901"},"policyList":[{"name":"合成产品","insured":{"name":"*乙","credentialNo":"CD12****8901"}}]}`,
			matches: ContentMatches{Name: 1, IDCard: 2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var input, want any
			if err := json.Unmarshal([]byte(tc.input), &input); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			got := assertContentJSON(t, input, want)
			if got.Matches != tc.matches {
				t.Fatalf("matches=%+v want=%+v", got.Matches, tc.matches)
			}
		})
	}
}

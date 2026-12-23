package masking

import (
	"context"
	"testing"

	"github.com/yogel/db-access-gateway/internal/control"
)

func TestContentPhoneAndNameRegression(t *testing.T) {
	cases := []struct {
		name, input, want string
		phones, names     int
	}{
		{"empty phones", `{"applicant":{"phone":""},"insured":[{"phone":""}]}`, `{"applicant":{"phone":""},"insured":[{"phone":""}]}`, 0, 0},
		{"null and missing", `{"applicant":{"phone":null},"insured":[{}]}`, `{"applicant":{"phone":null},"insured":[{}]}`, 0, 0},
		{"valid string and numeric phones", `{"applicant":{"phone":"13812345678"},"insured":[{"phone":13912345678}]}`, `{"applicant":{"phone":"138****5678"},"insured":[{"phone":"139****5678"}]}`, 2, 0},
		{"short phone remains hidden", `{"phone":"123"}`, `{"phone":"******"}`, 1, 0},
		{"phone aliases", `{"contact_phone":"","mobile":"13812345678"}`, `{"contact_phone":"","mobile":"138****5678"}`, 1, 0},
		{"names in nested content", `{"applicant":{"name":"张三"},"insured":[{"name":"张小明"},{"name":"欧阳小明"}]}`, `{"applicant":{"name":"*三"},"insured":[{"name":"张*明"},{"name":"欧*明"}]}`, 0, 3},
		{"empty labeled phone", `手机号：""`, `手机号：""`, 0, 0},
		{"empty unquoted phone", `手机号：`, `手机号：`, 0, 0},
		{"labeled phone and name", `姓名：张小明；手机号：13812345678`, `姓名：张*明；手机号：138****5678`, 1, 1},
		{"unlabeled phone", `联系 13812345678`, `联系 138****5678`, 1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyContent(context.Background(), tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if got.FullyHidden || got.MaskedSample != tc.want || got.Matches.Phone != tc.phones || got.Matches.Name != tc.names {
				t.Fatalf("got %+v; want sample=%q phones=%d names=%d", got, tc.want, tc.phones, tc.names)
			}
		})
	}
}

func TestNameSingleStarRegression(t *testing.T) {
	for _, tc := range []struct{ input, want any }{
		{"张三", "*三"}, {"张小明", "张*明"}, {"欧阳小明", "欧*明"},
		{"张", "******"}, {"", "******"}, {nil, nil},
	} {
		if got := Apply(tc.input, control.MaskRule{Mode: "name"}); got != tc.want {
			t.Errorf("input=%v got=%v want=%v", tc.input, got, tc.want)
		}
	}
}

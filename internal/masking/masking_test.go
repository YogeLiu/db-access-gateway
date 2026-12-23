package masking

import (
	"testing"

	"github.com/xwb1989/sqlparser"

	"github.com/yogel/db-access-gateway/internal/control"
)

func parse(t *testing.T, text string) sqlparser.Statement {
	t.Helper()
	stmt, err := sqlparser.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return stmt
}

func TestInvalidRuleIsRejected(t *testing.T) {
	fields := []Field{{Table: "people", Column: "phone", TableType: "BASE TABLE"}}
	negative := -1
	for _, rule := range []control.MaskRule{{Mode: ""}, {Mode: "unknown"}, {Mode: "partial", KeepPrefix: &negative}} {
		if _, err := Compile(parse(t, "select phone from people"), []control.MaskRule{rule}, fields); err == nil {
			t.Fatalf("invalid rule ignored: %+v", rule)
		}
	}
}

func TestReferencedTables(t *testing.T) {
	stmt := parse(t, "select u.id from users u join orders o on u.id=o.user_id where exists (select 1 from items) union select id from archive")
	got := map[string]bool{}
	for _, name := range ReferencedTables(stmt) {
		got[name] = true
	}
	for _, want := range []string{"users", "orders", "items", "archive"} {
		if !got[want] {
			t.Errorf("missing %s: %v", want, got)
		}
	}
	if names := ReferencedTables(nil); len(names) != 0 {
		t.Fatalf("SHOW INDEX plan: %v", names)
	}
}

func TestCompile(t *testing.T) {
	fields := []Field{{Table: "people", Column: "id", TableType: "BASE TABLE"}, {Table: "people", Column: "phone", TableType: "BASE TABLE"}, {Table: "other", Column: "phone", TableType: "BASE TABLE"}}
	rules := []control.MaskRule{{TableName: "people", ColumnName: "phone", Mode: "partial"}}
	cases := []struct {
		sql   string
		modes []string
	}{
		{"select * from people", []string{"", "partial"}},
		{"select p.phone as contact from people p", []string{"partial"}},
		{"select p.phone,o.phone from people p join other o on p.id=1", []string{"partial", ""}},
		{"select concat(phone,phone) from people", []string{"partial"}},
		{"select phone from people union all select phone from other", []string{"partial"}},
		{"select x.contact from (select phone as contact from people) x", []string{"partial"}},
		{"select phone, count(*) as fact_count from people where phone in ('13812345678') group by phone order by phone limit 100", []string{"partial", ""}},
		{"select count(phone),max(phone) from people", []string{"", "partial"}},
		{"select (select p.phone) from people p", []string{"partial"}},
		{"select phone from other", []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.sql, func(t *testing.T) {
			got, err := Compile(parse(t, tc.sql), rules, fields)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.modes) {
				t.Fatalf("output count %d", len(got))
			}
			for i, r := range got {
				if r.Mode != tc.modes[i] {
					t.Fatalf("column %d mode %q want %q", i, r.Mode, tc.modes[i])
				}
			}
		})
	}
	for _, sql := range []string{"select * from unknown_view", "select steal(phone) from people", "update people set phone='x' where id=1", "select other.steal(phone) from people", "select missing from people"} {
		if _, err := Compile(parse(t, sql), rules, fields); err == nil {
			t.Fatalf("unsafe query accepted: %s", sql)
		}
	}
}

func TestApply(t *testing.T) {
	for _, tc := range []struct {
		prefix, suffix int
		value          any
		want           any
	}{
		{3, 4, "13812345678", "138****5678"}, {0, 4, "13812345678", "****5678"}, {3, 0, "13812345678", "138****"}, {0, 0, "13812345678", "****"}, {3, 4, "张三", "******"}, {1, 0, "张三丰", "张****"}, {1, 1, nil, nil},
	} {
		r := control.MaskRule{Mode: "partial", KeepPrefix: &tc.prefix, KeepSuffix: &tc.suffix}
		if got := Apply(tc.value, r); got != tc.want {
			t.Fatalf("got %v want %v", got, tc.want)
		}
	}
	if got := Apply(123, control.MaskRule{Mode: "full"}); got != "******" {
		t.Fatal(got)
	}
	if got := Apply(123, control.MaskRule{}); got != 123 {
		t.Fatal(got)
	}
}

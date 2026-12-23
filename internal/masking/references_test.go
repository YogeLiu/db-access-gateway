package masking

import (
	"github.com/yogel/db-access-gateway/internal/control"
	"testing"
)

func TestSensitiveReferences(t *testing.T) {
	fields := []Field{{Table: "users", Column: "id", TableType: "BASE TABLE"}, {Table: "users", Column: "phone", TableType: "BASE TABLE"}, {Table: "others", Column: "id", TableType: "BASE TABLE"}, {Table: "others", Column: "phone", TableType: "BASE TABLE"}}
	rules := []control.MaskRule{{TableName: "users", ColumnName: "phone", Mode: "partial"}}
	for _, tc := range []struct {
		sql    string
		want   []string
		status string
	}{
		{"select id from users where phone = 'not-persisted'", []string{"users.phone:where"}, "complete"},
		{"select u.phone as contact from users u where id=1 order by contact", []string{"users.phone:select", "users.phone:order_by"}, "complete"},
		{"select u.* from users u where id=1", []string{"users.phone:select"}, "complete"},
		{"select count(phone) from users where id=1", []string{"users.phone:select"}, "complete"},
		{"select count(*) from users where id=1", nil, "complete"},
		{"select u.id from users u join others o on u.phone=o.phone where u.id=1", []string{"users.phone:join"}, "complete"},
		{"select x.contact from (select phone as contact from users where id=1) x where x.contact is not null", []string{"users.phone:select", "users.phone:where"}, "complete"},
		{"select id from users where exists (select id from others o where o.phone=users.phone)", []string{"users.phone:where"}, "complete"},
		{"select phone as contact from others where id=1 union all select phone from users where id=2 order by contact", []string{"users.phone:select", "users.phone:order_by"}, "complete"},
		{"select phone as contact,count(*) from users where id=1 group by contact having contact is not null order by 1", []string{"users.phone:select", "users.phone:group_by", "users.phone:having", "users.phone:order_by"}, "complete"},
		{"select o.phone from others o where id=1", nil, "complete"},
		{"select phone from users u join others o on u.id=o.id", nil, "unknown"},
		{"select * from missing", nil, "unknown"},
		{"select id from users where missing=1", nil, "unknown"},
		{"select u.id from users u where exists (select o.id from others o where o.phone='x')", nil, "complete"},
		{"update users set phone='x' where id=1", []string{"users.phone:update"}, "complete"},
		{"delete from users where phone='x'", []string{"users.phone:where"}, "complete"},
		{"insert into users (id,phone) values (1,'x')", []string{"users.phone:insert"}, "complete"},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			status, refs := References(parse(t, tc.sql), rules, fields)
			if status != tc.status {
				t.Fatalf("status=%s, refs=%+v", status, refs)
			}
			got := map[string]bool{}
			for _, r := range refs {
				got[r.Table+"."+r.Column+":"+r.Usage] = true
			}
			for _, key := range tc.want {
				if !got[key] {
					t.Errorf("missing %s: %+v", key, refs)
				}
			}
			if status == "complete" && len(got) != len(tc.want) {
				t.Errorf("unexpected references: %+v", refs)
			}
		})
	}
	status, refs := References(parse(t, "select phone from users"), nil, nil)
	if status != "unconfigured" || len(refs) != 0 {
		t.Fatalf("unconfigured=%s %+v", status, refs)
	}
}

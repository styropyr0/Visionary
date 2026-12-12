package analytics

import (
	"strings"
	"testing"
)

func TestDBErrClassify(t *testing.T) {
	for _, c := range []struct{ msg, stmt, want string }{
		{`relation "orders" does not exist`, `SELECT * FROM orders WHERE id = ?`, "missing_object"},
		{`column "total_cents" of relation "orders" does not exist`, `ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint`, "migration"},
		{`relation "users" already exists`, `CREATE TABLE users (id int)`, "migration"},
		{`Table 'app.users' already exists`, ``, "migration"},
		{`Duplicate column name 'email'`, ``, "migration"},
		{`ERROR: could not run migration 20241012_add_index: relation "x" does not exist`, ``, "migration"},
		{`invalid input syntax for type integer: "abc"`, `SELECT * FROM t WHERE id = ?`, "type"},
		{`value too long for type character varying(10)`, `INSERT INTO t VALUES (?)`, "type"},
		{`Incorrect integer value: 'x' for column 'age' at row 1`, ``, "type"},
		{`Data too long for column 'name' at row 1`, ``, "type"},
		{`operator does not exist: integer = text`, ``, "type"},
		{`duplicate key value violates unique constraint "users_email_key"`, `INSERT INTO users`, "constraint"},
		{`Duplicate entry 'a@b.c' for key 'users.email'`, ``, "constraint"},
		{`null value in column "name" violates not-null constraint`, ``, "constraint"},
		{`insert or update on table "o" violates foreign key constraint "o_u_fk"`, ``, "constraint"},
		{`syntax error at or near "FROM"`, ``, "syntax"},
		{`You have an error in your SQL syntax; check the manual`, ``, "syntax"},
		{`permission denied for table orders`, `SELECT 1`, "permission"},
		{`password authentication failed for user "app"`, ``, "permission"},
		{`deadlock detected`, ``, "lock"},
		{`Lock wait timeout exceeded; try restarting transaction`, ``, "lock"},
		{`canceling statement due to statement timeout`, ``, "timeout"},
		{`FATAL: remaining connection slots are reserved for non-replication superuser connections`, ``, "connection"},
		{`Error 1040: Too many connections`, ``, "connection"},
		{`could not extend file: No space left on device`, ``, "resource"},
		{`something odd happened`, ``, "other"},
	} {
		if got := dbErrClassify(c.msg, c.stmt); got != c.want {
			t.Errorf("%q (%q): %s, want %s", c.msg, c.stmt, got, c.want)
		}
	}
}

func TestDBErrNormalizeGroupsValues(t *testing.T) {
	a := dbErrNormalize(`duplicate key value violates unique constraint "users_email_key"` + "\nDETAIL: Key (email)=(a@b.c) already exists.")
	b := dbErrNormalize(`duplicate key value violates unique constraint "users_email_key"`)
	if a != b {
		t.Fatalf("%q != %q", a, b)
	}
	if dbErrNormalize(`invalid input syntax for type integer: "abc"`) != dbErrNormalize(`invalid input syntax for type integer: "99x"`) {
		t.Fatal("values should group")
	}
	if dbErrNormalize(`relation "orders" does not exist`) == dbErrNormalize(`relation "users" does not exist`) {
		t.Fatal("different tables are different problems")
	}
	if dbErrObject(`relation "orders" does not exist`) != "orders" || dbErrObject("Unknown column 'foo' in 'field list'") != "foo" {
		t.Fatal("object")
	}
	if c := dbErrCode(`ERROR: relation "x" does not exist (SQLSTATE 42P01)`); c != "42P01" {
		t.Fatalf("code %q", c)
	}
	if !strings.Contains(dbErrKindOf("migration").Hint, "migration") {
		t.Fatal("hint")
	}
}

package pg

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/lib/pq"
)

// migrateUser is a short-lived superuser that MigrateRoles needs to rename an old cluster's
// bootstrap superuser (a session cannot rename its own role). It has AdminPassword and is
// dropped when the migration is done.
const migrateUser = "ikemen_migrate"

// isAuthErr reports whether err is PostgreSQL refusing the login (wrong password or no such
// role: both answer 28P01) or the role (28000).
func isAuthErr(err error) bool {
	var pe *pq.Error
	return errors.As(err, &pe) && (pe.Code == "28P01" || pe.Code == "28000")
}

// scramVerifier returns PostgreSQL's SCRAM-SHA-256 verifier of password, so that a password
// never travels in an SQL statement (where a failed statement would print it in the server's
// log): PASSWORD 'SCRAM-SHA-256$4096:salt$StoredKey:ServerKey' stores it as it is.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const iter = 4096
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iter, b64(salt), b64(stored[:]), b64(mac(salted, "Server Key"))), nil
}

func passwordClause(password string) (string, error) {
	v, err := scramVerifier(password)
	if err != nil {
		return "", err
	}
	return " PASSWORD " + pq.QuoteLiteral(v), nil
}

// nakamaRoleAttrs are the nakama role's attributes: it may log in and nothing more.
const nakamaRoleAttrs = " LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB NOREPLICATION NOBYPASSRLS"

// serverFileRoles are the predefined roles that read or write the server's files or run
// programs on the host. The nakama role never has them.
var serverFileRoles = []string{"pg_execute_server_program", "pg_read_server_files", "pg_write_server_files"}

// MigrateRoles makes sure the cluster has its roles: AdminUser a superuser with
// AdminPassword, User an ordinary role (nakamaRoleAttrs) with Password and no server-file
// roles, the nakama database (when it exists) and everything in it owned by User. It runs at
// each start and does nothing when all that holds.
//
// A cluster made before AdminUser existed has User as its bootstrap superuser, which
// PostgreSQL 16 and later cannot demote. MigrateRoles renames that role to AdminUser (keeping
// it the bootstrap superuser), gives it AdminPassword, and creates User anew; the nakama
// database's tables and other objects then move from AdminUser to User. Each step is safe to
// repeat after an interruption. It reports whether it migrated an old cluster.
func (in Instance) MigrateRoles(ctx context.Context) (migrated bool, err error) {
	if err := in.check(); err != nil {
		return false, err
	}
	admin, err := in.Open("postgres")
	if err != nil {
		return false, err
	}
	err = admin.PingContext(ctx)
	if err != nil {
		admin.Close()
		if !isAuthErr(err) {
			return false, cleanErr(err)
		}
		if err := in.renameLegacySuperuser(ctx); err != nil {
			return false, err
		}
		migrated = true
		if admin, err = in.Open("postgres"); err != nil {
			return migrated, err
		}
	}
	defer admin.Close()
	if err := in.ensureNakamaRole(ctx, admin); err != nil {
		return migrated, err
	}
	return migrated, in.ensureOwnership(ctx)
}

// renameLegacySuperuser turns an old cluster's bootstrap superuser User into AdminUser, via
// migrateUser. It logs in as User with Password, which must be a superuser.
func (in Instance) renameLegacySuperuser(ctx context.Context) error {
	old, err := in.openAs(User, in.Password, "postgres")
	if err != nil {
		return err
	}
	var super bool
	err = old.QueryRowContext(ctx, "SELECT rolsuper FROM pg_roles WHERE rolname = current_user").Scan(&super)
	if err != nil {
		old.Close()
		if isAuthErr(err) {
			return errors.New("pg: neither the admin nor the nakama password of this database works (were secrets/<id>.json replaced?)")
		}
		return cleanErr(err)
	}
	if !super {
		old.Close()
		return errors.New("pg: the admin password does not work and the nakama role is not a superuser: cannot set up the database roles")
	}
	pw, err := passwordClause(in.AdminPassword)
	if err != nil {
		old.Close()
		return err
	}
	_, err = old.ExecContext(ctx, "DROP ROLE IF EXISTS "+pq.QuoteIdentifier(migrateUser))
	if err == nil {
		_, err = old.ExecContext(ctx, "CREATE ROLE "+pq.QuoteIdentifier(migrateUser)+" LOGIN SUPERUSER"+pw)
	}
	old.Close()
	if err != nil {
		return cleanErr(err)
	}

	mig, err := in.openAs(migrateUser, in.AdminPassword, "postgres")
	if err != nil {
		return err
	}
	defer mig.Close()
	tx, err := mig.BeginTx(ctx, nil)
	if err != nil {
		return cleanErr(err)
	}
	defer tx.Rollback()
	for _, q := range []string{
		"ALTER ROLE " + pq.QuoteIdentifier(User) + " RENAME TO " + pq.QuoteIdentifier(AdminUser),
		"ALTER ROLE " + pq.QuoteIdentifier(AdminUser) + pw,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return cleanErr(err)
		}
	}
	return cleanErr(tx.Commit())
}

// ensureNakamaRole creates or corrects User (on admin, a superuser session) and drops a
// leftover migrateUser.
func (in Instance) ensureNakamaRole(ctx context.Context, admin *sql.DB) error {
	pw, err := passwordClause(in.Password)
	if err != nil {
		return err
	}
	var exists bool
	if err := admin.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", User).Scan(&exists); err != nil {
		return cleanErr(err)
	}
	verb := "ALTER ROLE "
	if !exists {
		verb = "CREATE ROLE "
	}
	if _, err := admin.ExecContext(ctx, verb+pq.QuoteIdentifier(User)+nakamaRoleAttrs+pw); err != nil {
		return cleanErr(err)
	}
	var qs []string
	for _, r := range serverFileRoles {
		var member bool
		err := admin.QueryRowContext(ctx, "SELECT pg_has_role($1, $2, 'MEMBER')", User, r).Scan(&member)
		if err != nil {
			return cleanErr(err)
		}
		if member {
			qs = append(qs, "REVOKE "+pq.QuoteIdentifier(r)+" FROM "+pq.QuoteIdentifier(User))
		}
	}
	qs = append(qs, "DROP ROLE IF EXISTS "+pq.QuoteIdentifier(migrateUser))
	for _, q := range qs {
		if _, err := admin.ExecContext(ctx, q); err != nil {
			return cleanErr(err)
		}
	}
	return nil
}

// ownershipSQL gives User the nakama database's schemas, tables, views, sequences, routines
// and types that AdminUser owns (an old cluster's Nakama made them as the superuser). Indexes
// and sequences that belong to a table move with it.
var ownershipSQL = `DO $$
DECLARE
  adm oid := (SELECT oid FROM pg_roles WHERE rolname = '` + AdminUser + `');
  r record;
BEGIN
  FOR r IN SELECT n.nspname FROM pg_namespace n
    WHERE n.nspowner = adm AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
  LOOP
    EXECUTE format('ALTER SCHEMA %I OWNER TO ` + User + `', r.nspname);
  END LOOP;
  FOR r IN SELECT n.nspname, c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relowner = adm AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
      AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S', 'c')
      AND NOT (c.relkind = 'S' AND EXISTS (SELECT 1 FROM pg_depend d
        WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('a', 'i')))
  LOOP
    EXECUTE format('ALTER %s %I.%I OWNER TO ` + User + `',
      CASE r.relkind WHEN 'S' THEN 'SEQUENCE' WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
        WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'c' THEN 'TYPE' ELSE 'TABLE' END, r.nspname, r.relname);
  END LOOP;
  FOR r IN SELECT p.oid::regprocedure AS sig FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
    WHERE p.proowner = adm AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
      AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
  LOOP
    EXECUTE format('ALTER ROUTINE %s OWNER TO ` + User + `', r.sig);
  END LOOP;
  FOR r IN SELECT n.nspname, t.typname, t.typtype FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE t.typowner = adm AND t.typtype IN ('d', 'e', 'r') AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
      AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype = 'e')
  LOOP
    EXECUTE format('ALTER %s %I.%I OWNER TO ` + User + `',
      CASE r.typtype WHEN 'd' THEN 'DOMAIN' ELSE 'TYPE' END, r.nspname, r.typname);
  END LOOP;
END $$`

// ensureOwnership makes User the owner of the nakama database and of what is in it, when
// the database exists.
func (in Instance) ensureOwnership(ctx context.Context) error {
	admin, err := in.Open("postgres")
	if err != nil {
		return err
	}
	var owner string
	err = admin.QueryRowContext(ctx, "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1", Database).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		admin.Close()
		return nil
	}
	if err == nil && owner != User {
		_, err = admin.ExecContext(ctx, "ALTER DATABASE "+pq.QuoteIdentifier(Database)+" OWNER TO "+pq.QuoteIdentifier(User))
	}
	admin.Close()
	if err != nil {
		return cleanErr(err)
	}
	d, err := in.Open(Database)
	if err != nil {
		return err
	}
	defer d.Close()
	_, err = d.ExecContext(ctx, ownershipSQL)
	return cleanErr(err)
}

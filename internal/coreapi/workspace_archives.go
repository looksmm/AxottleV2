package coreapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"filippo.io/age"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/auth"
	"github.com/looksmm/AxottleV2/internal/coredata"
)

var archiveID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (s *Server) ArchivesReady(ctx context.Context, id string, manage, restore bool) (coredata.ArchiveAccess, error) {
	var access coredata.ArchiveAccess
	var create bool
	err := s.db.QueryRowContext(ctx, `SELECT a.is_bootstrap_superuser OR a.global_projects, p.rolsuper OR p.rolcreatedb FROM admins a JOIN pg_roles p ON p.rolname=current_user WHERE a.id=$1 AND a.status='active'`, id).Scan(&access.Global, &create)
	if err != nil || !access.Global {
		return access, err
	}
	ws := s.workspace
	config := ""
	if ws == nil || ws.dir == "" || ws.key == "" {
		config = "archive_storage"
	} else if u, err := url.Parse(ws.dsn); err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") {
		config = "postgres_uri"
	}
	access.CreateIssue, access.RestoreIssue = config, config
	if !manage {
		access.CreateIssue = "permission"
	} else if _, err := exec.LookPath("pg_dump"); config == "" && err != nil {
		access.CreateIssue = "pg_dump"
	}
	if !restore {
		access.RestoreIssue = "permission"
	} else if !create {
		access.RestoreIssue = "createdb"
	} else if _, err := exec.LookPath("pg_restore"); config == "" && err != nil {
		access.RestoreIssue = "pg_restore"
	}
	return access, nil
}

func (s *Server) workspaceArchives(w http.ResponseWriter, r *http.Request) {
	a := auth.AdminFromContext(r.Context())
	ctx := r.Context()
	access, err := s.ArchivesReady(ctx, a.ID, a.Can(auth.PermBackupsManage), a.Can(auth.PermBackupsRestore))
	if err != nil || !access.Global || !a.Can(auth.PermBackupsView) {
		failure(w, 403, "Нужен общий доступ к резервным копиям")
		return
	}
	mayRun, mayRestore := access.CanCreate(), access.CanRestore()
	if r.Method == "GET" {
		var rows json.RawMessage
		if err = s.db.QueryRowContext(ctx, "SELECT coalesce(json_agg(h),'[]') FROM (SELECT id,created_at,size_bytes,restored_db,restored_at FROM core_archives ORDER BY created_at DESC LIMIT 100) h").Scan(&rows); err != nil {
			failure(w, 500, "Не удалось получить список архивов")
			return
		}
		respond(w, 200, map[string]any{"archives": rows, "can_create": mayRun, "can_restore": mayRestore, "create_issue": access.CreateIssue, "restore_issue": access.RestoreIssue})
		return
	}
	id := r.PathValue("id")
	if (id == "" && !mayRun) || (id != "" && (!mayRestore || !archiveID.MatchString(id))) {
		failure(w, 403, "Проверьте права, pg_dump, pg_restore и CREATEDB")
		return
	}
	var input struct {
		confirmation
		Confirm string `json:"confirm"`
	}
	if !decode(w, r, &input) {
		return
	}
	if id != "" && input.Confirm != id {
		failure(w, 400, "Подтвердите выбранный архив")
		return
	}
	if !s.confirmWorkspace(w, r, input.confirmation) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(11 * time.Minute))
	// The transaction holds only a mutex. pg_dump and CREATE DATABASE use their own connections.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		failure(w, 503, "База недоступна")
		return
	}
	defer tx.Rollback()
	var locked bool
	if tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended('axottle.local-archive',196))").Scan(&locked) != nil || !locked {
		failure(w, 409, "Уже идёт работа с архивом")
		return
	}
	if id == "" {
		id = opaque(16)
		if err = s.createArchive(ctx, id); err != nil {
			s.log(r, "backup.create_failed", "archive", id)
			failure(w, 500, "Не удалось создать архив. Проверьте место на диске, права каталога и версию pg_dump.")
			return
		}
		s.log(r, "backup.create", "archive", id)
		respond(w, 201, map[string]string{"id": id})
		return
	}
	name, err := s.restoreArchive(ctx, id)
	if err != nil {
		s.log(r, "backup.restore_failed", "archive", id)
		failure(w, 409, "Не удалось проверить и восстановить архив. Рабочая база не переключалась.")
		return
	}
	s.log(r, "backup.restore_copy", "archive", id)
	respond(w, 201, map[string]string{"database": name})
}

// No DSN in process arguments. Retain the configured libpq TLS policy. Refuse
// ambiguous connections rather than backing up the wrong database.
func (ws *workspace) postgres(ctx context.Context, db, tool string, args ...string) (*exec.Cmd, error) {
	cfg, err := pgx.ParseConfig(ws.dsn)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(ws.dsn)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") {
		return nil, errors.New("PostgreSQL URI required")
	}
	if db == "" {
		db = cfg.Database
	}
	command := exec.CommandContext(ctx, tool, args...)
	command.Env = []string{"PGDATABASE=" + db, "PGHOST=" + cfg.Host, "PGPORT=" + strconv.Itoa(int(cfg.Port)), "PGUSER=" + cfg.User, "PGPASSWORD=" + cfg.Password, "PGCONNECT_TIMEOUT=8", "LC_ALL=C", "PATH=" + os.Getenv("PATH")}
	for k, v := range map[string]string{"sslmode": "PGSSLMODE", "sslrootcert": "PGSSLROOTCERT", "sslcert": "PGSSLCERT", "sslkey": "PGSSLKEY", "sslpassword": "PGSSLPASSWORD"} {
		if q := u.Query().Get(k); q != "" {
			command.Env = append(command.Env, v+"="+q)
		}
	}
	return command, nil
}
func (ws *workspace) archiveKey(id string) string {
	mac := hmac.New(sha256.New, []byte(ws.key))
	mac.Write([]byte("axottle/backup/v1/" + id))
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Server) createArchive(ctx context.Context, id string) error {
	ws := s.workspace
	if ws.key == "" || ws.dir == "" {
		return errors.New("installation not configured")
	}
	dir := filepath.Join(ws.dir, "archives")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	recipient, err := age.NewScryptRecipient(ws.archiveKey(id))
	if err != nil {
		return err
	}
	recipient.SetWorkFactor(16)
	h := sha256.New()
	out, err := age.Encrypt(io.MultiWriter(f, h), recipient)
	if err != nil {
		return err
	}
	cmd, err := ws.postgres(ctx, "", "pg_dump", "--format=custom", "--no-owner", "--no-privileges", "--no-password")
	if err != nil {
		return err
	}
	cmd.Stdout = out
	if err = cmd.Run(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	path := filepath.Join(dir, id+".age")
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO core_archives(id,size_bytes,sha256) VALUES($1,$2,$3)", id, info.Size(), hex.EncodeToString(h.Sum(nil)))
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
func (s *Server) restoreArchive(ctx context.Context, id string) (string, error) {
	var expected string
	if err := s.db.QueryRowContext(ctx, "SELECT sha256 FROM core_archives WHERE id=$1", id).Scan(&expected); err != nil {
		return "", err
	}
	ws := s.workspace
	f, err := os.Open(filepath.Join(ws.dir, "archives", id+".age"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	identity, err := age.NewScryptIdentity(ws.archiveKey(id))
	if err != nil {
		return "", err
	}
	identity.SetMaxWorkFactor(16)
	// Authenticate the entire file before allowing any SQL to run. No plaintext temporary dump.
	h := sha256.New()
	raw, err := age.Decrypt(io.TeeReader(f, h), identity)
	if err != nil {
		return "", err
	}
	if _, err = io.Copy(io.Discard, raw); err != nil || expected != hex.EncodeToString(h.Sum(nil)) {
		return "", errors.New("archive integrity check failed")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return "", err
	}
	raw, err = age.Decrypt(f, identity)
	if err != nil {
		return "", err
	}
	cfg, err := pgx.ParseConfig(ws.dsn)
	if err != nil {
		return "", err
	}
	name := "axottle_restore_" + opaque(12)
	sqlName := pgx.Identifier{name}.Sanitize()
	cmd, err := ws.postgres(ctx, name, "pg_restore", "--dbname="+name, "--exit-on-error", "--no-owner", "--no-privileges", "--single-transaction", "--no-password")
	if err != nil {
		return "", err
	}
	if _, err = s.db.ExecContext(ctx, "CREATE DATABASE "+sqlName+" TEMPLATE template0 ALLOW_CONNECTIONS false"); err != nil {
		return "", err
	}
	done := false
	defer func() {
		if !done {
			clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = s.db.ExecContext(clean, "DROP DATABASE "+sqlName)
		}
	}()
	if _, err = s.db.ExecContext(ctx, "REVOKE ALL ON DATABASE "+sqlName+" FROM PUBLIC"); err != nil {
		return "", err
	}
	if _, err = s.db.ExecContext(ctx, "ALTER DATABASE "+sqlName+" ALLOW_CONNECTIONS true"); err != nil {
		return "", err
	}
	cmd.Stdin = raw
	if err = cmd.Run(); err != nil {
		return "", err
	}
	cfg.Database = name
	scratch := stdlib.OpenDB(*cfg)
	defer scratch.Close()
	var valid bool
	if err = scratch.QueryRowContext(ctx, `SELECT current_database()=$1 AND EXISTS(SELECT 1 FROM admins WHERE is_bootstrap_superuser)
 AND EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='004_workspace') AND to_regclass('public.nodes') IS NOT NULL AND to_regclass('public.connection_bundles') IS NOT NULL`, name).Scan(&valid); err != nil || !valid {
		return "", fmt.Errorf("restore verification failed")
	}
	if _, err = scratch.ExecContext(ctx, `DELETE FROM sessions; UPDATE core_mcp_access SET revoked_at=now() WHERE revoked_at IS NULL;
 UPDATE agent_enrollment_tokens SET revoked_at=now() WHERE used_at IS NULL AND revoked_at IS NULL; DELETE FROM core_telegram_binding;`); err != nil {
		return "", err
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE core_archives SET restored_db=$2,restored_at=now() WHERE id=$1", id, name); err != nil {
		return "", err
	}
	done = true
	return name, nil
}

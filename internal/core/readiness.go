package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/looksmm/AxottleV2-engine/enginebridge"
)

// A successful protocol handshake applies to this Unix listener. Public
// readiness still probes the service, and a replaced listener needs a new handshake.
func (s *Server) compatible(ctx context.Context) (error, bool) {
	if s.engine == nil || s.config.Readiness != nil {
		return s.readiness(ctx)
	}
	info, err := os.Stat(s.config.EngineSocket)
	if err != nil {
		return err, false
	}
	s.statusMu.Lock()
	valid := s.verifiedSocket != nil && os.SameFile(info, s.verifiedSocket)
	if !valid {
		if s.verifiedSocket != nil {
			s.engine.Close()
		}
		s.statusUntil = time.Time{}
		s.verifiedUntil = time.Time{}
	}
	reuse := valid && time.Now().Before(s.verifiedUntil)
	s.statusMu.Unlock()
	if reuse {
		return nil, false
	}
	return s.readiness(ctx)
}

// A single in-flight probe and a short TTL bound public readiness work.
func (s *Server) readiness(ctx context.Context) (error, bool) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	s.statusMu.Lock()
	if time.Now().Before(s.statusUntil) {
		err, database := s.statusErr, s.statusDatabase
		s.statusMu.Unlock()
		return err, database
	}
	s.statusMu.Unlock()
	// This probe is shared by other requests for its entire TTL. A browser
	// closing its own request must not publish a canceled result for everyone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	database := false
	var verified os.FileInfo
	var until time.Time
	if s.engine != nil {
		before, _ := os.Stat(s.config.EngineSocket)
		var id enginebridge.Identity
		id, err = s.engine.Identity(ctx)
		if err == nil {
			err = id.Validate(s.config.Version)
		}
		after, statErr := os.Stat(s.config.EngineSocket)
		verified = after
		if err == nil {
			if before == nil || statErr != nil || !os.SameFile(before, after) {
				err = fmt.Errorf("engine listener changed during handshake")
			} else {
				until = time.Now().Add(15 * time.Second)
			}
		}
	}
	if err == nil && s.config.Readiness != nil {
		err = s.config.Readiness(ctx)
		database = err != nil
	} else if err == nil && s.engine == nil && s.database != nil {
		err = s.database.PingContext(ctx)
		database = err != nil
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.verifiedSocket, s.verifiedUntil = verified, until
	s.statusErr, s.statusDatabase = err, database
	s.statusUntil = time.Now().Add(time.Second)
	return err, database
}

// Only idempotent reads used to open the Flow canvas may wait for a
// transient handshake failure. No application request has been sent yet.
func flowPageRead(r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.RawPath != "" {
		return false
	}
	tail, ok := strings.CutPrefix(r.URL.Path, "/api/v1/connection-units/")
	if !ok {
		return r.URL.Path == "/api/v1/connection-units"
	}
	id, resource, _ := strings.Cut(tail, "/")
	return id != "" && (resource == "" || resource == "graph" || resource == "versions")
}

func transientIdentityError(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF)
}

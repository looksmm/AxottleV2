package flowtools

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"runtime"
	"time"
)

var updateSocket = "/run/axottlev2-update.sock"

type updateRequest struct {
	Target   string `json:"target_version"`
	Sequence int    `json:"sequence"`
	Commit   string `json:"commit"`
	Digest   string `json:"digest"`
}

func requestFor(m releaseManifest) updateRequest {
	return updateRequest{m.Version, m.Sequence, m.Commit, m.Linux[runtime.GOARCH].SHA256}
}

type updateReply struct {
	Status     string    `json:"status"`
	Target     string    `json:"target_version,omitempty"`
	Phase      string    `json:"phase,omitempty"`
	Updated    time.Time `json:"updated_at"`
	CanTrigger bool      `json:"can_trigger"`
	Reason     string    `json:"blocked_reason,omitempty"`
}

func updaterPresent() bool {
	info, err := os.Lstat(updateSocket)
	return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == 0600
}

func callUpdater(req updateRequest) (updateReply, error) {
	var reply updateReply
	conn, err := net.DialTimeout("unix", updateSocket, 2*time.Second)
	if err != nil {
		return reply, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return reply, err
	}
	err = json.NewDecoder(io.LimitReader(conn, 2048)).Decode(&reply)
	return reply, err
}

func archiveStatus(s channelState) updateReply {
	if !updaterPresent() {
		return updateReply{Status: "unavailable", Reason: "Служба обновлений не подключена."}
	}
	reply, err := callUpdater(updateRequest{})
	if err != nil {
		return updateReply{Status: "unavailable", Reason: "Служба обновлений недоступна."}
	}
	if reply.Status == "running" || reply.Status == "unavailable" ||
		(reply.Status == "failed" && !s.Checked.After(reply.Updated)) {
		return reply
	}
	if s.Status == "available" && s.Release.installable() {
		return updateReply{Target: s.Version, CanTrigger: true, Updated: s.Checked}
	}
	if s.Status == "current" {
		return updateReply{Status: "succeeded", Phase: "done", Target: installedLabel(), Updated: s.Checked}
	}
	if reply.Status == "succeeded" && reply.Target == installedLabel() {
		return reply
	}
	return updateReply{}
}

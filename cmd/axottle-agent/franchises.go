package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/looksmm/axottle/internal/botpoll"
)

// Fetch fresh leases before each long poll. No bot keys in tasks, agent files or logs.
func runFranchises(ctx context.Context, c *http.Client, origin, key string) {
	var b [20]byte
	rand.Read(b[:])
	session := hex.EncodeToString(b[:])
	rpc := func(ctx context.Context, path string, v botpoll.Request, dst any) error {
		res, e := nativeRequest(ctx, c, origin, key, "POST", "/agent/v1/franchises/"+path, v)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nativeHeartbeatHTTPError(res.StatusCode)
		}
		if dst == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 512))
			return nil
		}
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(dst)
	}
	var busy sync.Map
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		var list []botpoll.Assignment
		delay := 25 * time.Second
		if rpc(ctx, "lease", botpoll.Request{Session: session}, &list) == nil && len(list) > 0 {
			delay = time.Second * 2
			for _, a := range list {
				if _, ok := busy.LoadOrStore(a.ID, true); ok {
					continue
				}
				workers.Go(func() {
					defer busy.Delete(a.ID)
					child, cancel := context.WithTimeout(ctx, 22*time.Second)
					defer cancel()
					_ = botpoll.Poll(child, a, session, func(ctx context.Context, r botpoll.Request) error { return rpc(ctx, "event", r, nil) })
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

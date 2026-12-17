package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/tcprelay"
)

const relayUnit = "axottle-tcp-relay"

type relayManager struct {
	dir, unit, owner string
	ctl              func(context.Context, ...string) (string, error)
	probe            func(context.Context, bool) error
}

func manageTCPRelay(ctx context.Context, p nativePolicy, t productionTask) (any, error) {
	var q tcprelay.Config
	if !p.nodeServices || !nativeTaskID.MatchString(p.agentID) || !nativeTaskID.MatchString(p.ManagedEgressNode) || p.validateRestarts() != nil || p.ReceiptDir == "" ||
		strictTask(t.Payload, &q) != nil || !q.Valid() {
		return nil, errors.New("Недопустимая конфигурация Relay или нет прав на управление службой")
	}
	lock, err := lockServiceChanges(p.ReceiptDir)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	manager := relayManager{"/etc/systemd/system", relayUnit, p.ManagedEgressNode, runSystemctl, q.Probe}
	if err = manager.run(ctx, q, t.Kind); err != nil {
		return nil, err
	}
	return map[string]any{"removed": t.Kind == "relay.remove", "verified": t.Kind != "relay.remove"}, nil
}

func (m relayManager) units(q tcprelay.Config) [2]string {
	marker := "# Managed by Axottle Relay v1 " + m.owner + "\n"
	return [2]string{marker + fmt.Sprintf(`[Unit]
Description=Axottle TCP relay listener
[Socket]
ListenStream=%s:%d
NoDelay=yes
FreeBind=yes
[Install]
WantedBy=sockets.target
`, q.ListenIP, q.Port), marker + fmt.Sprintf(`[Unit]
Description=Axottle TCP relay
Requires=%s.socket
After=%s.socket
[Service]
ExecStart=/usr/lib/systemd/systemd-socket-proxyd --connections-max=%d %s:443
DynamicUser=yes
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_UNIX
RestrictSUIDSGID=yes
CapabilityBoundingSet=
Restart=on-failure
RestartSec=2
`, m.unit, m.unit, q.Limit, q.TargetIP)}
}

func (m relayManager) run(ctx context.Context, q tcprelay.Config, action string) error {
	sock, svc := m.unit+".socket", m.unit+".service"
	paths := [2]string{filepath.Join(m.dir, sock), filepath.Join(m.dir, svc)}
	units := m.units(q)
	n := 0
	for i, path := range paths {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
			return errors.New("Обнаружен посторонний файл Relay")
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != units[i] {
			return errors.New("Файл Relay изменён или принадлежит другой установке")
		}
		n++
	}
	for i, name := range []string{sock, svc} {
		out, err := m.ctl(ctx, "show", "--property=LoadState,FragmentPath,DropInPaths", name)
		if err != nil || !strings.Contains(out, "DropInPaths=\n") || !(strings.Contains(out, "LoadState=not-found\n") || n == 2 && strings.Contains(out, "FragmentPath="+paths[i]+"\n")) {
			return errors.New("Не удалось подтвердить принадлежность службы Relay. Проверьте конфликты systemd")
		}
	}
	if n == 1 {
		return errors.New("Неполная пара файлов Relay. Проверьте состояние systemd")
	}
	if action == "relay.inspect" {
		if n != 2 {
			return errors.New("Файлы TCP-ретранслятора отсутствуют")
		}
		if _, err := m.ctl(ctx, "is-active", "--quiet", sock); err != nil {
			return errors.New("Сокет TCP-ретранслятора не запущен")
		}
		return m.probe(ctx, true)
	}
	if action == "relay.remove" {
		if n == 0 {
			return nil
		}
		return m.uninstall(ctx, sock, svc, paths)
	}
	if action != "relay.apply" {
		return errors.New("Неизвестная операция Relay")
	}
	if st, e := os.Stat("/usr/lib/systemd/systemd-socket-proxyd"); e != nil || st.Mode()&0111 == 0 {
		return errors.New("На сервере отсутствует systemd-socket-proxyd")
	}
	if err := m.probe(ctx, false); err != nil {
		return err
	}
	if n == 0 {
		listener, err := net.Listen("tcp4", net.JoinHostPort(q.ListenIP, strconv.Itoa(q.Port)))
		if err != nil {
			return errors.New("Адрес Relay недоступен или порт уже занят")
		}
		listener.Close()
		for i, path := range paths {
			if err := writeNewUnit(path, units[i]); err != nil {
				if i == 1 {
					_ = os.Remove(paths[0])
				}
				return err
			}
		}
	}
	_, err := m.ctl(ctx, "daemon-reload")
	if err == nil {
		_, err = m.ctl(ctx, "enable", "--now", sock)
	}
	if err == nil {
		_, err = m.ctl(ctx, "is-active", "--quiet", sock)
	}
	if err == nil {
		err = m.probe(ctx, true)
	}
	if err != nil {
		if n == 0 {
			cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if e := m.uninstall(cleanup, sock, svc, paths); e != nil {
				return errors.Join(err, e)
			}
		}
		return fmt.Errorf("Проверка локального пути Relay не прошла: %w", err)
	}
	return nil
}

func writeNewUnit(path, body string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".axottle-relay-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(body); err == nil {
		err = f.Chmod(0644)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Link(f.Name(), path) // Never replace an unrelated unit.
}

func (m relayManager) uninstall(ctx context.Context, sock, svc string, paths [2]string) error {
	if _, err := m.ctl(ctx, "stop", sock, svc); err != nil {
		return errors.New("Не удалось остановить Relay")
	}
	if _, err := m.ctl(ctx, "disable", sock); err != nil {
		return errors.New("Не удалось отключить автозапуск Relay")
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	_, err := m.ctl(ctx, "daemon-reload")
	return err
}

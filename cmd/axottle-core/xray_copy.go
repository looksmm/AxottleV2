package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// Offline conversion of an exported profile. Never use a URL, follow an
// input symlink, write subscriber data to stdout or replace an existing file.
func copySubscription(input, output string) (int, error) {
	readError := errors.New("для импорта нужен обычный файл XRAY_JSON размером до 8 МиБ")
	src, err := os.OpenFile(input, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, readError
	}
	defer src.Close()
	if s, err := src.Stat(); err != nil || !s.Mode().IsRegular() || s.Size() > xraycfg.MaxSubscriptionBytes {
		return 0, readError
	}
	data, err := io.ReadAll(io.LimitReader(src, xraycfg.MaxSubscriptionBytes+1))
	if err != nil {
		return 0, readError
	}
	result, n, err := xraycfg.FlatSubscription(data)
	if err != nil {
		return 0, err
	}
	// Link only the completed, private file into its final name. Unlike
	// rename, this also rejects a concurrent writer or a dangling symlink.
	writeError := errors.New("не удалось сохранить закрытую копию в выбранном каталоге")
	tmp, err := os.CreateTemp(filepath.Dir(output), ".axottle-xray-*")
	if err != nil {
		return 0, writeError
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(result)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return 0, writeError
	}
	if err := os.Link(tmp.Name(), output); err != nil {
		if os.IsExist(err) {
			return 0, errors.New("файл назначения уже существует, выберите новое имя")
		}
		return 0, writeError
	}
	return n, nil
}

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

const initialPasswordFileName = "initial-admin-password"

// initialPasswordFile keeps a generated admin password out of logs. It is staged before
// the admin user is created so a write failure cannot leave an unknown password behind.
type initialPasswordFile struct {
	path    string
	tmpPath string
}

func stageInitialPassword(dir, password string) (*initialPasswordFile, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, "."+initialPasswordFileName+"-*")
	if err != nil {
		return nil, err
	}
	f := &initialPasswordFile{path: filepath.Join(dir, initialPasswordFileName), tmpPath: tmp.Name()}
	if err := tmp.Chmod(0o600); err == nil {
		_, err = fmt.Fprintln(tmp, password)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			return f, nil
		}
	} else {
		_ = tmp.Close()
	}
	f.discard()
	return nil, err
}

func (f *initialPasswordFile) commit() error {
	if err := os.Rename(f.tmpPath, f.path); err != nil {
		f.discard()
		return err
	}
	return nil
}

func (f *initialPasswordFile) discard() {
	if f != nil {
		_ = os.Remove(f.tmpPath)
	}
}

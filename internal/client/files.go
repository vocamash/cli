package client

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/vocamash/cli/skills/vocamash"
)

// Keep the temporary file on the same filesystem so the new file appears
// in one operation. CreateTemp starts with permissions 0600.
func replace(path string, data []byte, mode os.FileMode) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".vcm-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Chmod(mode)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func tokenPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "vocamash", "token"), nil
}

func privateFile(path string, dir bool) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if (dir && !info.IsDir()) || (!dir && !info.Mode().IsRegular()) {
		return nil, fmt.Errorf("unexpected file type at %q", path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("restrict access to %q to its owner", path)
	}
	return info, nil
}

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,255}$`)

func saveToken(token string) error {
	if !tokenPattern.MatchString(token) {
		return errors.New("invalid login token")
	}
	path, err := tokenPath()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if _, err = privateFile(filepath.Dir(path), true); err != nil {
		return err
	}
	return replace(path, []byte(token+"\n"), 0600)
}

// An environment override never changes which credential is stored on disk.
func credential() (token, path string, err error) {
	if raw := os.Getenv("VCM_TOKEN"); raw != "" {
		token = strings.TrimSpace(raw)
	} else {
		path, err = tokenPath()
		if err != nil {
			return "", "", err
		}
		token, err = readToken(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", "", errors.New("run vcm auth login or set VCM_TOKEN")
		}
		if err != nil {
			return "", "", err
		}
	}
	if !tokenPattern.MatchString(token) {
		return "", "", errors.New("invalid credential; run vcm auth login or check VCM_TOKEN")
	}
	return token, path, nil
}

func readToken(path string) (string, error) {
	if _, err := privateFile(filepath.Dir(path), true); err != nil {
		return "", err
	}
	info, err := privateFile(path, false)
	if err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("credential file changed while opening")
	}
	data, err := readBounded(file, 512)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func (c *command) install(root string, force bool) error {
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		root = filepath.Join(home, ".agents", "skills")
	}
	dir := filepath.Join(root, "vocamash")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("refusing to install into a linked skill directory")
	}
	path := filepath.Join(dir, "SKILL.md")
	info, err = os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return errors.New("refusing to overwrite a linked or non-regular skill file")
	case !force:
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, vocamash.Skill) {
			return fmt.Errorf("existing skill differs at %q; use --force to replace it", path)
		}
		return c.print(object{"installed": true, "path": path})
	}
	if err := replace(path, vocamash.Skill, 0644); err != nil {
		return err
	}
	return c.print(object{"installed": true, "path": path})
}

package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// InstallVerifyTimeout bounds the verify command of an install (D-477).
const InstallVerifyTimeout = 30 * time.Second

// verifyFile is the last verify result under the service directory.
const verifyFile = "run/verify"

type verifyResult struct {
	SHA    string `json:"sha"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// InstallVerified installs releases/<sha> and verifies it (D-477). When the
// check fails it puts releases/<prev> back (none when prev is empty), records
// the failed commit as the last verify result and returns an owner-facing
// error saying whether the old files are back.
func (s *Service) InstallVerified(ctx context.Context, clk clock.Clock, releases, sha, prev string) error {
	if err := s.InstallFiles(filepath.Join(releases, sha)); err != nil {
		return err
	}
	err := s.checkInstalled(ctx, clk)
	res := verifyResult{SHA: sha, OK: err == nil}
	if err != nil {
		res.Detail = err.Error()
	}
	if b, merr := json.Marshal(res); merr == nil {
		_ = os.MkdirAll(filepath.Join(s.Dir, "run"), 0o700)
		_ = os.WriteFile(filepath.Join(s.Dir, verifyFile), b, 0o600)
	}
	switch {
	case err == nil:
		return nil
	case prev == "" || prev == sha:
		return fmt.Errorf("安装后验证失败：%w；没有旧版本可恢复，安装目录里是未通过验证的新文件", err)
	}
	if rerr := s.InstallFiles(filepath.Join(releases, prev)); rerr != nil {
		return fmt.Errorf("安装后验证失败：%w；恢复旧版本 %s 也失败：%v，请立即检查 %s", err, prev[:min(len(prev), 8)], rerr, s.InstallDir)
	}
	return fmt.Errorf("安装后验证失败：%w；已恢复旧版本 %s", err, prev[:min(len(prev), 8)])
}

// checkInstalled runs the verify command in install_dir, or without one checks
// that every artifact is there and executable; an install_modes entry without
// exec bits declares a data file, which needs only to exist.
func (s *Service) checkInstalled(ctx context.Context, clk clock.Clock) error {
	if len(s.Verify) > 0 {
		ctx, cancel := clock.WithTimeout(ctx, clk, InstallVerifyTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, s.Verify[0], s.Verify[1:]...)
		cmd.Dir = s.InstallDir
		out, err := cmd.CombinedOutput()
		switch {
		case err == nil:
			return nil
		case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
			return fmt.Errorf("验证命令超过 %s", InstallVerifyTimeout)
		}
		return fmt.Errorf("验证命令失败：%v：%s", err, lastText(string(out), 200))
	}
	for _, a := range s.Artifacts {
		name := filepath.Base(a)
		fi, err := os.Stat(filepath.Join(s.InstallDir, name))
		if err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s 不存在或不是普通文件", name)
		}
		if m, declared := s.modes[a]; !(declared && m&0o111 == 0) && fi.Mode()&0o111 == 0 {
			return fmt.Errorf("%s 不可执行（权限 %04o）", name, fi.Mode().Perm())
		}
	}
	return nil
}

// VerifyText is the status suffix for the last verify of an install service
// ("" before the first one): its commit and, for a failure, why.
func (s *Service) VerifyText() string {
	var res verifyResult
	b, err := os.ReadFile(filepath.Join(s.Dir, verifyFile))
	if err != nil || json.Unmarshal(b, &res) != nil {
		return ""
	}
	sha := res.SHA[:min(len(res.SHA), 8)]
	if res.OK {
		return "；验证通过 " + sha
	}
	return fmt.Sprintf("；验证失败 %s：%s", sha, lastText(res.Detail, 120))
}

func lastText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}

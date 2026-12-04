// Package ocr 管理常驻的 Python OCR 子进程（ddddocr），用于识别东航 112 的验证码。
//
// 依赖目标机：python3（Windows 为 python）+ pip install ddddocr。
// 脚本内嵌在二进制里，首次调用时解压到临时目录并拉起子进程；可用 OCR_SCRIPT 指定外部脚本。
// 子进程协议：stdin 每行一张图片的 base64，stdout 每行一个识别结果，出错输出 ERROR:xxx。
package ocr

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

//go:embed ocr_server.py
var scriptSrc string

// Server OCR 子进程管理器。
type Server struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.Writer
	stdout  *bufio.Scanner
	pyPath  string // python 解释器
	script  string // 脚本路径
	starts  int    // 启动次数
	stderr  *bytes.Buffer
	lastErr error
}

var std = &Server{}

// pythonBin 解析 Python 解释器：OCR_PYTHON > python（Windows）/ python3（其他）。
func pythonBin() string {
	if configured := strings.TrimSpace(os.Getenv("OCR_PYTHON")); configured != "" {
		return configured
	}
	candidates := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		candidates = []string{"python", "python3"}
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path
		}
	}
	return candidates[0]
}

func scriptPath() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("OCR_SCRIPT")); configured != "" {
		return configured, nil
	}
	target := filepath.Join(os.TempDir(), "arrivaltracker_ocr_server.py")
	if _, err := os.Stat(target); err != nil || os.Getenv("OCR_SCRIPT_REFRESH") == "1" {
		if err := os.WriteFile(target, []byte(scriptSrc), 0o644); err != nil {
			return "", fmt.Errorf("写出 OCR 脚本失败：%w", err)
		}
	}
	return target, nil
}

// start 拉起子进程（调用方需持锁）。
func (s *Server) start() error {
	if s.cmd != nil && s.cmd.Process != nil && s.cmd.ProcessState == nil {
		return nil
	}
	script, err := scriptPath()
	if err != nil {
		return err
	}
	s.script = script
	s.pyPath = pythonBin()
	s.stderr = &bytes.Buffer{}

	cmd := exec.Command(s.pyPath, script)
	cmd.Stderr = io.MultiWriter(os.Stderr, s.stderr)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("创建 OCR 管道失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("创建 OCR 管道失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 %s 失败（需 python3 + pip install ddddocr）：%w", s.pyPath, err)
	}
	s.cmd = cmd
	s.stdin = stdin
	s.stdout = bufio.NewScanner(stdout)
	s.stdout.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	s.starts++
	return nil
}

// Recognize 识别一张验证码图片，返回识别文本。
func Recognize(image []byte) (string, error) {
	return std.recognize(image)
}

func (s *Server) recognize(image []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.start(); err != nil {
		s.lastErr = err
		return "", err
	}
	line := base64.StdEncoding.EncodeToString(image)
	if _, err := fmt.Fprintln(s.stdin, line); err != nil {
		// 管道断了 → 重启一次再试
		s.kill()
		if startErr := s.start(); startErr != nil {
			s.lastErr = startErr
			return "", startErr
		}
		if _, err := fmt.Fprintln(s.stdin, line); err != nil {
			s.lastErr = err
			return "", fmt.Errorf("写入 OCR 子进程失败：%w", err)
		}
	}
	if !s.stdout.Scan() {
		s.kill()
		err := fmt.Errorf("OCR 子进程无响应（已重启，下次调用重试）%s", s.stderrHint())
		s.lastErr = err
		return "", err
	}
	out := strings.TrimSpace(s.stdout.Text())
	if strings.HasPrefix(out, "ERROR:") {
		err := errors.New("OCR 识别失败：" + strings.TrimPrefix(out, "ERROR:"))
		s.lastErr = err
		return "", err
	}
	s.lastErr = nil
	return out, nil
}

func (s *Server) stderrHint() string {
	if s.stderr == nil {
		return ""
	}
	text := strings.TrimSpace(s.stderr.String())
	if text == "" {
		return ""
	}
	// Python 的 traceback 最后一行才是真正原因（ModuleNotFoundError 等）
	lines := strings.Split(text, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line != "" {
			return "：" + line
		}
	}
	return ""
}

// Ping 探活：子进程协议有响应（哪怕识别报错）即视为存活。
func Ping() error {
	s := std
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.start(); err != nil {
		s.lastErr = err
		return err
	}
	if _, err := fmt.Fprintln(s.stdin, base64.StdEncoding.EncodeToString(pingImg)); err != nil {
		s.lastErr = err
		return err
	}
	if !s.stdout.Scan() {
		s.kill()
		err := fmt.Errorf("OCR 子进程无响应%s", s.stderrHint())
		s.lastErr = err
		return err
	}
	s.lastErr = nil
	return nil
}

func (s *Server) kill() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
	s.cmd = nil
}

// Close 停止子进程（应用退出时调用）。
func Close() {
	std.mu.Lock()
	defer std.mu.Unlock()
	std.kill()
}

// Status 诊断信息（/api/ocr 使用）。
func Status() map[string]any {
	s := std
	s.mu.Lock()
	defer s.mu.Unlock()
	alive := s.cmd != nil && s.cmd.Process != nil && s.cmd.ProcessState == nil
	status := map[string]any{
		"alive":    alive,
		"python":   s.pyPath,
		"script":   s.script,
		"restarts": s.starts,
	}
	if s.lastErr != nil {
		status["error"] = s.lastErr.Error()
	}
	return status
}

// pingImg 1x1 透明 PNG（仅探活）。
var pingImg = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
	0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
	0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x62, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
	0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

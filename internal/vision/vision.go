// Package vision 把截图处理成模型能吃的 data URL。
//
// 关键不是"能不能编码"，而是**控制体积**：一张 5K 屏截图 base64 后几 MB，
// 既贵又慢，还会把上下文挤爆。这里统一缩到长边 1280、JPEG 质量 70。
package vision

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MaxEdge 是送模型前的最长边像素。
const MaxEdge = 1280

// Encode 返回 data:image/jpeg;base64,... 形式，可直接放进 OpenAI 的 image_url。
func Encode(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("截图不存在: %w", err)
	}

	small, err := shrink(path, MaxEdge)
	if err != nil || small == "" {
		small = path // 缩不了就用原图，别让功能整个不可用
	}
	raw, err := os.ReadFile(small)
	if err != nil {
		return "", err
	}
	if small != path {
		_ = os.Remove(small)
	}

	mime := "image/png"
	switch strings.ToLower(filepath.Ext(small)) {
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
}

// shrink 用系统自带的 sips 缩放并转 JPEG（macOS 一定有，零依赖）。
func shrink(path string, maxEdge int) (string, error) {
	out := filepath.Join(os.TempDir(),
		fmt.Sprintf("denia-vision-%d.jpg", time.Now().UnixNano()))
	cmd := exec.Command("/usr/bin/sips",
		"-Z", strconv.Itoa(maxEdge),
		"-s", "format", "jpeg",
		"-s", "formatOptions", "70",
		path, "--out", out)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if _, err := os.Stat(out); err != nil {
		return "", err
	}
	return out, nil
}

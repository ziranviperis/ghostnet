// Package config 管理用户级配置：展示名与监听端口。
//
// 它存在的意义是让"正常使用"不需要任何命令行参数：第一次启动问一次名字，之后
// 一律从文件读。端口有固定默认值，正常情况下用户不需要知道它的存在。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ziranviperis/ghostnet/internal/atomicfile"
)

// Version 是配置文件格式的版本。
const Version = 1

// FileName 是配置文件的文件名，位于配置目录下。
const FileName = "config.json"

// DefaultPort 是没有配置时的监听端口。
//
// 固定端口的代价是可能被占用；好处是防火墙规则可以提前开好。M2 阶段先固定。
const DefaultPort uint16 = 9000

// Config 是持久化的用户配置。
type Config struct {
	Name string
	Port uint16
}

// file 是磁盘上的结构。和 Config 分开是为了让 JSON 里带版本号，而内存里的类型不必
// 背着一个用不到的字段。
type file struct {
	V    int    `json:"v"`
	Name string `json:"name"`
	Port uint16 `json:"port"`
}

// Path 返回配置文件在 root 下的完整路径。
func Path(root string) string {
	return filepath.Join(root, FileName)
}

// Load 读取配置。
//
// 第二个返回值是"文件是否存在"：首次启动时它不是错误，调用方据此决定要不要引导
// 用户。文件存在但内容坏了则是真错误——那种情况下猜着用会让问题更难查。
func Load(root string) (Config, bool, error) {
	data, err := os.ReadFile(Path(root))
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, fmt.Errorf("读取配置: %w", err)
	}

	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return Config{}, true, fmt.Errorf("解析配置: %w", err)
	}
	if f.V != Version {
		return Config{}, true, fmt.Errorf("配置版本不支持：%d", f.V)
	}

	c := Config{Name: strings.TrimSpace(f.Name), Port: f.Port}
	if c.Port == 0 {
		c.Port = DefaultPort
	}
	return c, true, nil
}

// Save 把配置原子地写回磁盘。
func Save(root string, c Config) error {
	if c.Port == 0 {
		c.Port = DefaultPort
	}

	data, err := json.MarshalIndent(file{V: Version, Name: c.Name, Port: c.Port}, "", "  ")
	if err != nil {
		return fmt.Errorf("编码配置: %w", err)
	}
	data = append(data, '\n')

	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("创建配置目录: %w", err)
	}
	if err := atomicfile.Write(Path(root), data, 0o600); err != nil {
		return fmt.Errorf("写入配置: %w", err)
	}
	return nil
}

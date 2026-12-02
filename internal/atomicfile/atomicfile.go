// Package atomicfile 提供整文件的原子替换：读者要么看到旧内容，要么看到新内容，
// 绝不会看到写了一半的文件。
//
// 做法是同目录下的临时文件 + rename。必须同目录，因为跨文件系统的 rename 不是原子
// 操作；也必须在同一个目录里留下临时文件，否则 rename 可能失败。
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write 把 data 原子地写到 path。
//
// perm 作用于最终文件。中途任何一步失败都会清掉临时文件，不会留下垃圾。
func Write(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	// 失败路径统一清场：临时文件不属于任何调用方，留着只会在目录里堆垃圾。
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	// CreateTemp 建出来是 0600，但显式设一次更保险：调用方要的权限可能更严。
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

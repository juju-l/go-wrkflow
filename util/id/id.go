// Package id 提供零依赖的 UUID v4 生成，用于运行期实例等标识。
package id

import (
	"crypto/rand"
	"fmt"
)

// New 返回 RFC 4122 Version 4 UUID 字符串，形如 123e4567-e89b-42d3-a56a-426614174000。
// 随机字节由 crypto/rand 提供；版本位与变区位按 v4 规范置位。
func New() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	// version 4：高 4 位置 0100。
	b[6] = (b[6] & 0x0f) | 0x40
	// variant RFC 4122：高 2 位置 10。
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

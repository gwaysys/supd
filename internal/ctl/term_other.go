//go:build !linux && !darwin
// +build !linux,!darwin

package ctl

import "fmt"

func disableEcho(fd int) (func() error, error) {
	return nil, fmt.Errorf("当前平台不支持关闭终端回显，请使用管道或 --fd 传入密钥")
}

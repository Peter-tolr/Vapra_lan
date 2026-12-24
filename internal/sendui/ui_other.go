//go:build !windows

package sendui

import (
	"errors"

	"vapralan/internal/sendpc"
)

// Run is Windows-only. The send service can still be automated with -no-window.
func Run(*sendpc.Server) error {
	return errors.New("发送浮窗仅支持 Windows；请使用 -no-window 运行发送服务")
}

func RunIntegrated(*sendpc.Server, UploadSource) error {
	return errors.New("整合浮窗仅支持 Windows；自动验收请加 -no-window")
}

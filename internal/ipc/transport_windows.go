//go:build windows

package ipc

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// ListenControl creates a Windows Named Pipe restricted strictly to the current OS user SID.
func ListenControl(pipePath string) (net.Listener, error) {
	sddl, err := currentUserPipeSDDL()
	if err != nil {
		return nil, err
	}
	cfg := &winio.PipeConfig{
		SecurityDescriptor: sddl,
		MessageMode:        false,
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	}
	ln, err := winio.ListenPipe(pipePath, cfg)
	if err != nil {
		return nil, fmt.Errorf("listen control named pipe %s: %w", pipePath, err)
	}
	return ln, nil
}

// DialControl connects to the local user's TamuMux control named pipe.
func DialControl(ctx context.Context, pipePath string) (net.Conn, error) {
	timeout := 3 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 && d < timeout {
			timeout = d
		}
	}
	return winio.DialPipeContext(ctx, pipePath)
}

func currentUserPipeSDDL() (string, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return "", fmt.Errorf("open process token: %w", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get token user: %w", err)
	}
	sidStr := user.User.Sid.String()
	// Protected DACL granting Generic All strictly to the current user SID.
	return fmt.Sprintf("D:P(A;;GA;;;%s)", sidStr), nil
}

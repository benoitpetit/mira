package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// State identifies the local daemon listener without storing credentials.
type State struct {
	Address string `json:"address"`
	PID     int    `json:"pid"`
}

func StatePath(dataDir string) string { return filepath.Join(dataDir, "daemon.json") }

func WriteState(path string, state State) error {
	if state.PID <= 0 || !isLoopbackAddress(state.Address) {
		return errors.New("daemon state must contain a process ID and loopback address")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create daemon state directory: %w", err)
	}
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode daemon state: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create daemon state: %w", err)
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return fmt.Errorf("secure daemon state: %w", err)
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write daemon state: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync daemon state: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close daemon state: %w", err)
	}
	return nil
}

func ReadState(path string) (State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, fmt.Errorf("decode daemon state: %w", err)
	}
	if state.PID <= 0 || !isLoopbackAddress(state.Address) {
		return State{}, errors.New("daemon state is invalid")
	}
	return state, nil
}

func RemoveState(path string, ownerPID int) error {
	state, err := ReadState(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if state.PID != ownerPID {
		return fmt.Errorf("daemon state belongs to process %d", state.PID)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove daemon state: %w", err)
	}
	return nil
}

func isLoopbackAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" {
		return false
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return false
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *Client) Status(ctx context.Context) error { return c.get(ctx, "/status") }

func (c *Client) Shutdown(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/shutdown", nil)
	if err != nil {
		return err
	}
	return c.doStatusRequest(req, http.StatusAccepted)
}

func (c *Client) get(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+path, nil)
	if err != nil {
		return err
	}
	return c.doStatusRequest(req, http.StatusOK)
}

func (c *Client) doStatusRequest(req *http.Request, expected int) error {
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("contact MIRA daemon: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != expected {
		return fmt.Errorf("MIRA daemon returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// WaitForState polls the status endpoint until the daemon is responsive or the
// supplied context expires. State-file writes alone are not treated as ready.
func WaitForState(ctx context.Context, path, token string, timeout time.Duration) (State, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		state, err := ReadState(path)
		if err == nil {
			client := NewClient(state.Address, token, 250*time.Millisecond)
			if err = client.Status(deadline); err == nil {
				return state, nil
			}
		}
		lastErr = err
		select {
		case <-deadline.Done():
			if lastErr != nil {
				return State{}, fmt.Errorf("MIRA daemon did not become ready: %w", lastErr)
			}
			return State{}, fmt.Errorf("MIRA daemon did not become ready: %w", deadline.Err())
		case <-ticker.C:
		}
	}
}

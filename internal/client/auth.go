package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"
)

func (c *command) auth(ctx context.Context, action string) error {
	if action == "login" {
		return c.login(ctx)
	}
	if action != "status" && action != "logout" {
		return errors.New("usage: vcm auth login|status|logout")
	}
	token, path, err := credential()
	if err != nil {
		return err
	}
	if action == "status" {
		response, err := c.request(ctx, http.MethodGet, agentAPI+"/me", token, "", nil, false)
		if err != nil {
			return err
		}
		var status struct {
			ID     string   `json:"id"`
			Kind   string   `json:"kind"`
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal(response, &status); err != nil || status.ID == "" || status.Kind == "" {
			return errors.New("invalid status response")
		}
		return c.print(status)
	}
	_, err = c.request(ctx, http.MethodDelete, agentAPI+"/me", token, "", nil, false)
	var problem *apiError
	if err != nil && !(errors.As(err, &problem) && problem.status == http.StatusUnauthorized) {
		return err
	}
	if path == "" {
		fmt.Fprintln(c.errOut, "Unset VCM_TOKEN to stop using the revoked credential.")
	} else {
		// A concurrent login may have already saved a different credential.
		current, err := readToken(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if current == token {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return c.print(object{"logged_out": true})
}

type device struct {
	VerificationURL string `json:"verification_url"`
	UserCode        string `json:"user_code"`
	DeviceCode      string `json:"device_code"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

var verificationURL = regexp.MustCompile(`^https://vocamash\.com/connect\?request=[a-zA-Z0-9_-]{1,256}$`)
var userCode = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *command) login(ctx context.Context) error {
	if os.Getenv("VCM_TOKEN") != "" {
		return errors.New("unset VCM_TOKEN before device login")
	}
	data, err := c.request(ctx, http.MethodPost, "/api/cli/login", "", "application/json", []byte("{}"), false)
	if err != nil {
		return err
	}
	var d device
	if json.Unmarshal(data, &d) != nil || !verificationURL.MatchString(d.VerificationURL) || !userCode.MatchString(d.UserCode) ||
		!tokenPattern.MatchString(d.DeviceCode) || d.Interval < 1 || d.Interval > 60 || d.ExpiresIn < 1 || d.ExpiresIn > 3600 {
		return errors.New("invalid device login challenge")
	}
	fmt.Fprintf(c.errOut, "Open %s\nApprove only if the code matches %s\n", d.VerificationURL, d.UserCode)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(d.ExpiresIn)*time.Second)
	defer cancel()
	poll := url.Values{"device_code": {d.DeviceCode}}.Encode()
	interval := time.Duration(d.Interval) * time.Second
	for {
		if err := c.sleep(ctx, interval); err != nil {
			return fmt.Errorf("device login ended: %w", err)
		}
		result, err := c.request(ctx, http.MethodPost, "/api/cli/poll", "", "application/x-www-form-urlencoded", []byte(poll), false)
		if err != nil {
			var problem *apiError
			if errors.As(err, &problem) && problem.status == 400 {
				switch problem.code {
				case "authorization_pending":
					continue
				case "slow_down":
					interval += 5 * time.Second
					continue
				}
			}
			return err
		}
		var login struct {
			Token string `json:"access_token"`
		}
		if json.Unmarshal(result, &login) != nil || !tokenPattern.MatchString(login.Token) {
			return errors.New("invalid device login result")
		}
		if err = saveToken(login.Token); err != nil {
			// No usable credential exists locally. Avoid leaving the grant active.
			_, revokeErr := c.request(ctx, http.MethodDelete, agentAPI+"/me", login.Token, "", nil, false)
			if revokeErr != nil {
				fmt.Fprintln(c.errOut, "Revoke the new CLI connection from your Vocamash console.")
			}
			return fmt.Errorf("cannot save credential: %w", err)
		}
		return c.print(object{"logged_in": true})
	}
}

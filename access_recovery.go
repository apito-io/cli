package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/manifoldco/promptui"
)

// Access recovery: when an account's apt_ token lacks a capability a command
// needs, the CLI offers to fix it in place instead of failing. "Grant in the
// browser" runs the device login with the missing access prefilled, waits for
// the approval, stores the new token on the same account, checks it again and
// lets the command continue.

var capabilityDeniedRe = regexp.MustCompile(`CAPABILITY_DENIED: missing capability ([a-z][a-z_]*\.[a-z][a-z_]*)`)

// missingCapabilityFromError returns the capability named in a server
// CAPABILITY_DENIED error, or "" when err is something else.
func missingCapabilityFromError(err error) string {
	if err == nil {
		return ""
	}
	m := capabilityDeniedRe.FindStringSubmatch(err.Error())
	if len(m) != 2 {
		return ""
	}
	return m[1]
}

// accessTokenInfo is the part of GET /system/access-tokens/me the CLI uses.
type accessTokenInfo struct {
	Name             string   `json:"name"`
	Preset           string   `json:"preset"`
	ProjectGrantMode string   `json:"project_grant_mode"`
	ProjectIDs       []string `json:"project_ids"`
	TenantGrantMode  string   `json:"tenant_grant_mode"`
	Capabilities     []string `json:"capabilities"`
}

func (c *SystemClient) accessTokenInfo() (*accessTokenInfo, error) {
	if c == nil || !IsAccessToken(c.token) {
		return nil, fmt.Errorf("not an apt_ access token")
	}
	var out struct {
		Token *accessTokenInfo `json:"token"`
	}
	if err := c.getJSON("/system/access-tokens/me", &out); err != nil {
		return nil, err
	}
	if out.Token == nil {
		return nil, fmt.Errorf("server did not describe the token")
	}
	return out.Token, nil
}

// missingCapabilities lists the capabilities in need that have does not hold.
// The server stores tokens with implied capabilities already expanded.
func missingCapabilities(have, need []string) []string {
	held := make(map[string]bool, len(have))
	for _, c := range have {
		held[strings.TrimSpace(c)] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range need {
		c = strings.TrimSpace(c)
		if c == "" || held[c] || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// deviceAccessScope is what the CLI asks the approval page to prefill.
type deviceAccessScope struct {
	// ConsoleURL is the account's saved console; the approval page opens there.
	ConsoleURL       string
	Capabilities     []string
	Missing          []string
	ProjectGrantMode string
	ProjectIDs       []string
	TenantGrantMode  string
	Reason           string
}

// newDeviceAccessScope asks for everything the token already had plus what is
// missing, keeping its project and tenant grants, so the new token replaces the
// old one without losing access.
func newDeviceAccessScope(info *accessTokenInfo, missing []string, projectID, reason string) *deviceAccessScope {
	s := &deviceAccessScope{Missing: missing, Reason: reason, ProjectGrantMode: "all_admin_projects", TenantGrantMode: "all"}
	caps := map[string]bool{}
	if info != nil {
		for _, c := range info.Capabilities {
			caps[c] = true
		}
		if info.ProjectGrantMode != "" {
			s.ProjectGrantMode = info.ProjectGrantMode
			s.ProjectIDs = append(s.ProjectIDs, info.ProjectIDs...)
		}
		if info.TenantGrantMode != "" && info.TenantGrantMode != "selected" {
			s.TenantGrantMode = info.TenantGrantMode
		}
	}
	for _, c := range missing {
		caps[c] = true
	}
	for c := range caps {
		s.Capabilities = append(s.Capabilities, c)
	}
	sort.Strings(s.Capabilities)
	if s.ProjectGrantMode == "selected" && projectID != "" && !containsString(s.ProjectIDs, projectID) {
		s.ProjectIDs = append(s.ProjectIDs, projectID)
	}
	return s
}

// applyTo adds the scope to the approval page URL. A nil scope leaves it as is.
func (s *deviceAccessScope) applyTo(page string) string {
	if s == nil || len(s.Capabilities) == 0 {
		return page
	}
	u, err := url.Parse(page)
	if err != nil {
		return page
	}
	q := u.Query()
	q.Set("preset", "custom")
	q.Set("capabilities", strings.Join(s.Capabilities, ","))
	if len(s.Missing) > 0 {
		q.Set("missing", strings.Join(s.Missing, ","))
	}
	if s.ProjectGrantMode != "" {
		q.Set("project_grant_mode", s.ProjectGrantMode)
	}
	if s.ProjectGrantMode == "selected" && len(s.ProjectIDs) > 0 {
		q.Set("project_ids", strings.Join(s.ProjectIDs, ","))
	}
	if s.TenantGrantMode != "" {
		q.Set("tenant_grant_mode", s.TenantGrantMode)
	}
	if s.Reason != "" {
		q.Set("reason", s.Reason)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// accessGap is one account whose token cannot do what the command needs.
type accessGap struct {
	Side      string // FROM / TO, for messages
	Account   string
	ProjectID string
	Reason    string // command name shown on the approval page
	Need      []string
}

// errAccessNotGranted is returned when the user chose to exit.
var errAccessNotGranted = errors.New("access not granted")

var accessRecoveryInteractive = stdinIsTerminal

func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// accessRecoveryChoice is swapped in tests.
var accessRecoveryChoice = promptAccessRecoveryChoice

const (
	choiceGrant = "grant"
	choiceCheck = "check"
	choiceExit  = "exit"
)

func promptAccessRecoveryChoice(gap accessGap, missing []string) string {
	items := []string{
		"Grant the missing access in the browser (opens the console, then continues here)",
		"Check again (I changed the token or ran apito login in another terminal)",
		"Exit",
	}
	sel := promptui.Select{
		Label: fmt.Sprintf("%s account %q is missing %s", gap.Side, gap.Account, strings.Join(missing, ", ")),
		Items: items,
	}
	idx, _, err := sel.Run()
	if err != nil {
		return choiceExit
	}
	return []string{choiceGrant, choiceCheck, choiceExit}[idx]
}

// accessBrowserGrant is swapped in tests.
var accessBrowserGrant = completeBrowserLoginScoped

// ensureAccountAccess makes sure client's token holds gap.Need. It returns the
// token to use from now on: the same one, or a new one the user approved in the
// browser. The client is updated in place. Tokens the CLI cannot inspect (not
// apt_, or an older server) pass through; the reactive path still catches a
// CAPABILITY_DENIED later.
func ensureAccountAccess(client *SystemClient, gap accessGap) error {
	info, err := client.accessTokenInfo()
	if err != nil {
		return nil
	}
	missing := missingCapabilities(info.Capabilities, gap.Need)
	if len(missing) == 0 {
		return nil
	}
	return recoverAccountAccess(client, gap, info, missing)
}

// recoverFromCapabilityDenied handles a CAPABILITY_DENIED error from a call
// already made. It returns nil when the access is now in place and the caller
// should retry, or the original error otherwise.
func recoverFromCapabilityDenied(client *SystemClient, gap accessGap, callErr error) error {
	capability := missingCapabilityFromError(callErr)
	if capability == "" {
		return callErr
	}
	info, _ := client.accessTokenInfo()
	need := append(append([]string{}, gap.Need...), capability)
	have := []string(nil)
	if info != nil {
		have = info.Capabilities
	}
	if info != nil && containsString(info.Capabilities, capability) {
		// The token holds the capability, so the denial is about its project or
		// tenant grant. A new capability will not fix that.
		return fmt.Errorf("%w\n%s account %q has %s but the server still denied it: the token's project grant (%s) may not cover project %s. Fix the token in the console (Access tokens) or run: apito login %s",
			callErr, gap.Side, gap.Account, capability, info.ProjectGrantMode, gap.ProjectID, gap.Account)
	}
	missing := missingCapabilities(have, need)
	gap.Need = need
	if err := recoverAccountAccess(client, gap, info, missing); err != nil {
		if errors.Is(err, errAccessNotGranted) {
			return callErr
		}
		return err
	}
	return nil
}

// withAccessRecovery runs fn and, when it fails with CAPABILITY_DENIED, offers
// to grant the access and runs fn again.
func withAccessRecovery(client *SystemClient, gap accessGap, fn func() error) error {
	for {
		err := fn()
		if err == nil {
			return nil
		}
		if rerr := recoverFromCapabilityDenied(client, gap, err); rerr != nil {
			return rerr
		}
	}
}

func recoverAccountAccess(client *SystemClient, gap accessGap, info *accessTokenInfo, missing []string) error {
	print_warning(fmt.Sprintf("%s account %q: its token (%s) is missing %s", gap.Side, gap.Account, tokenLabel(info), strings.Join(missing, ", ")))
	if !accessRecoveryInteractive() || dumpYes {
		return fmt.Errorf("%s account %q is missing %s. Run the command in a terminal to grant it in the browser, or create a token with that access and run: apito login %s",
			gap.Side, gap.Account, strings.Join(missing, ", "), gap.Account)
	}
	for {
		switch accessRecoveryChoice(gap, missing) {
		case choiceGrant:
			if err := grantAccessInBrowser(client, gap, info, missing); err != nil {
				print_error(err.Error())
				continue
			}
		case choiceCheck:
			if err := reloadAccountToken(client, gap.Account); err != nil {
				print_error(err.Error())
			}
		default:
			return errAccessNotGranted
		}
		fresh, err := client.accessTokenInfo()
		if err != nil {
			print_error(fmt.Sprintf("could not check the token: %s", redactSecrets(err.Error())))
			continue
		}
		info = fresh
		missing = missingCapabilities(fresh.Capabilities, gap.Need)
		if len(missing) == 0 {
			print_check(fmt.Sprintf("%s account %q now has %s", gap.Side, gap.Account, strings.Join(gap.Need, ", ")))
			return nil
		}
		print_warning(fmt.Sprintf("%s account %q is still missing %s", gap.Side, gap.Account, strings.Join(missing, ", ")))
	}
}

func grantAccessInBrowser(client *SystemClient, gap accessGap, info *accessTokenInfo, missing []string) error {
	acc, err := getAccountConfig(gap.Account)
	if err != nil {
		return err
	}
	kind := acc.Kind
	if kind == "" {
		kind = "custom"
	}
	server := acc.ServerURL
	if server == "" {
		server = client.baseURL()
	}
	scope := newDeviceAccessScope(info, missing, gap.ProjectID, gap.Reason)
	scope.ConsoleURL = acc.ConsoleURL
	fmt.Fprintf(os.Stderr, "Approve the request in the browser. Waiting for it here...\n")
	res, err := accessBrowserGrant(server, kind, gap.Account, scope)
	if err != nil {
		return fmt.Errorf("browser grant: %w", err)
	}
	if err := replaceAccountToken(gap.Account, res.Token); err != nil {
		return err
	}
	client.token = res.Token
	if info != nil && info.Name != "" {
		print_status(fmt.Sprintf("The previous token %q still works until you revoke it in the console (Access tokens).", info.Name))
	}
	return nil
}

// replaceAccountToken stores a new token on an existing account. Unlike
// apito login it keeps the default account and the account's kind and server.
func replaceAccountToken(name, token string) error {
	cfg, err := loadCLIConfig()
	if err != nil {
		return err
	}
	acc, ok := cfg.Accounts[name]
	if !ok {
		return fmt.Errorf("account %q not found", name)
	}
	acc.SetToken(token)
	cfg.Accounts[name] = acc
	if err := saveCLIConfig(cfg); err != nil {
		return err
	}
	print_success(fmt.Sprintf("Saved the new token on account %s", name))
	return nil
}

// reloadAccountToken picks up a token stored by another process.
func reloadAccountToken(client *SystemClient, name string) error {
	acc, err := getAccountConfig(name)
	if err != nil {
		return err
	}
	if t := acc.Token(); t != "" {
		client.token = t
	}
	return nil
}

func tokenLabel(info *accessTokenInfo) string {
	if info == nil {
		return "unknown token"
	}
	name := info.Name
	if name == "" {
		name = "unnamed"
	}
	if info.Preset != "" {
		return fmt.Sprintf("%s, %s", name, info.Preset)
	}
	return name
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

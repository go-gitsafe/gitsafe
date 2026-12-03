package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-gitsafe/gitsafe/cliflags"
	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/spf13/cobra"
)

// removeCmd is `ghrunner remove --org O --id N [--name X]`: the API half of a
// removal, for a runner whose machine is already gone (GARM deletes the VM and
// GitHub keeps the OFFLINE entry). It needs no host and no ssh.
//
// It reads the runner first and sends no DELETE unless the runner is offline,
// idle and, when --name is given, named so: a removal by number must not take
// out a runner that is working, or a different one than the caller meant.
func removeCmd() *cobra.Command {
	var org, name string
	var id int
	c := &cobra.Command{
		Use:   "remove --org ORG --id N [--name NAME]",
		Short: "Delete an OFFLINE, idle runner registration through the API (no host)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !validOrg(org) || id <= 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "usage: ghrunner remove --org ORG --id N [--name NAME]")
				return cliflags.Status(2)
			}
			token, err := ghauth.Read(ghauth.DefaultPath())
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "ghrunner:", err)
				return cliflags.Status(1)
			}
			if code := removeOrgRunner(apiBase, token, org, id, name, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return cliflags.Status(code)
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&org, "org", "", "the organization that owns the runner")
	f.IntVar(&id, "id", 0, "the runner's id, as the API lists it")
	f.StringVar(&name, "name", "", "refuse unless the runner has exactly this name")
	return c
}

// apiBase is a variable so a test points it at an httptest server.
var apiBase = "https://api.github.com"

// validOrg accepts only what a GitHub login can hold, so the name can never
// add a path segment ("x/../../repos/o/r") to the request.
func validOrg(org string) bool {
	if org == "" || len(org) > 39 {
		return false
	}
	for _, r := range org {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}

func removeOrgRunner(base, token, org string, id int, name string, stdout, stderr io.Writer) int {
	path := fmt.Sprintf("/orgs/%s/actions/runners/%d", org, id)
	call := func(method string) ([]byte, int, error) {
		req, err := http.NewRequest(method, base+path, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := httpDo(req)
		if err != nil {
			// Never the request, which carries the Authorization header.
			return nil, 0, fmt.Errorf("%s %s: request failed", method, path)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return b, resp.StatusCode, err
	}
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "ghrunner: "+format+" — nothing was deleted\n", a...)
		return 1
	}

	b, code, err := call(http.MethodGet)
	switch {
	case err != nil:
		return refuse("reading runner %d: %v", id, err)
	case code == http.StatusNotFound:
		return refuse("runner %d of %s does not exist (HTTP 404)", id, org)
	case code != http.StatusOK:
		return refuse("reading runner %d: HTTP %d", id, code)
	}
	var r struct {
		ID     int    `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
		Busy   bool   `json:"busy"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.ID != id {
		return refuse("runner %d: the API answered with something that is not that runner", id)
	}
	switch {
	case name != "" && r.Name != name:
		return refuse("runner %d is named %q, not %q", id, r.Name, name)
	case r.Status != "offline":
		return refuse("runner %d (%s) is %q, not offline", id, r.Name, r.Status)
	case r.Busy:
		return refuse("runner %d (%s) is busy", id, r.Name)
	}

	if _, code, err := call(http.MethodDelete); err != nil {
		fmt.Fprintf(stderr, "ghrunner: removing runner %d: %v\n", id, err)
		return 1
	} else if code != http.StatusNoContent {
		fmt.Fprintf(stderr, "ghrunner: removing runner %d: HTTP %d\n", id, code)
		return 1
	}
	// A 204 says the request was accepted; only a 404 says the entry is gone.
	if _, code, err := call(http.MethodGet); err != nil || code != http.StatusNotFound {
		got := fmt.Sprint("HTTP ", code)
		if err != nil {
			got = err.Error()
		}
		fmt.Fprintf(stderr, "ghrunner: runner %d was deleted (204) but reading it back did not give 404: %s\n", id, got)
		return 1
	}
	fmt.Fprintf(stdout, "removed runner %d (%s) of %s; it now reads 404\n", id, strings.TrimSpace(r.Name), org)
	return 0
}

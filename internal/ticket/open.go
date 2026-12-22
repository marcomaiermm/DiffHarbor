package ticket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// ErrRefused is a tracker that doesn't know the project, or whose key has no access to it.
var ErrRefused = errors.New("no such project, or the key has no access to it")

// Open opens a ticket in project ("WID", a Linear team's key) of the active tracker, in its backlog. It returns the
// ticket's key, and its address where the tracker names one.
func Open(ctx context.Context, project, title, body string) (key, url string, err error) {
	provider, err := Active()
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	switch provider {
	case "itsaplan":
		key, err = openItsaplan(ctx, project, title, body)
	case "linear":
		key, url, err = openLinear(ctx, project, title, body)
	default:
		err = errors.New("no tracker configured")
	}
	if err == nil && key == "" {
		err = errors.New("the answer names no ticket")
	}
	return key, url, wrap(provider, err)
}

func openItsaplan(ctx context.Context, project, title, body string) (string, error) {
	cols, err := projectColumns(ctx, project)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(cols, func(c idColumn) bool { return c.StateType == "backlog" })
	if at < 0 {
		at = slices.IndexFunc(cols, func(c idColumn) bool { return c.StateType == "unstarted" })
	}
	if at < 0 {
		return "", errors.New("the project has no backlog or unstarted column")
	}
	b, _ := json.Marshal(map[string]any{"columnId": cols[at].ID, "title": title, "description": body})
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/projects/%s/issues", URL, project), bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("x-api-key", APIKey)
	req.Header.Set("Content-Type", "application/json")
	var is struct{ Identifier string }
	found, err := fetch(req, &is)
	if !found && err == nil {
		err = ErrRefused
	}
	return is.Identifier, err
}

func openLinear(ctx context.Context, team, title, body string) (key, url string, err error) {
	var teams struct {
		Teams struct{ Nodes []struct{ ID string } }
	}
	if err := linearQL(ctx, `query($key: String!) { teams(filter: {key: {eq: $key}}) { nodes { id } } }`, map[string]any{"key": team}, &teams); err != nil {
		return "", "", err
	}
	if len(teams.Teams.Nodes) == 0 {
		return "", "", ErrRefused
	}
	var out struct {
		IssueCreate struct {
			Issue struct{ Identifier, URL string }
		}
	}
	err = linearQL(ctx, `mutation($input: IssueCreateInput!) { issueCreate(input: $input) { issue { identifier url } } }`,
		map[string]any{"input": map[string]string{"teamId": teams.Teams.Nodes[0].ID, "title": title, "description": body}}, &out)
	return out.IssueCreate.Issue.Identifier, out.IssueCreate.Issue.URL, err
}

// linearQL runs a GraphQL query; v gets its data.
func linearQL(ctx context.Context, query string, vars map[string]any, v any) error {
	q, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, err := http.NewRequestWithContext(ctx, "POST", linearURL, bytes.NewReader(q))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", LinearKey) // a personal API key goes without "Bearer"
	req.Header.Set("Content-Type", "application/json")
	out := struct {
		Errors []struct{ Message string }
		Data   any
	}{Data: v}
	found, err := fetch(req, &out)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrRefused
	case len(out.Errors) > 0:
		return errors.New(out.Errors[0].Message)
	}
	return nil
}

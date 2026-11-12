package jira

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
)

type pageValues[T any] struct {
	Values []T  `json:"values"`
	IsLast bool `json:"isLast"`
}

// agilePages follows startAt/isLast pagination of an agile endpoint.
func agilePages[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	var all []T
	for startAt := 0; ; {
		var page pageValues[T]
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?startAt=%d", path, startAt), nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Values...)
		if page.IsLast || len(page.Values) == 0 {
			return all, nil
		}
		startAt += len(page.Values)
	}
}

func (c *Client) Boards(ctx context.Context) ([]Board, error) {
	type raw struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	}
	vals, err := agilePages[raw](ctx, c, "/rest/agile/1.0/board")
	if err != nil {
		return nil, err
	}
	boards := make([]Board, len(vals))
	for i, v := range vals {
		boards[i] = Board(v)
	}
	return boards, nil
}

func (c *Client) BoardProjects(ctx context.Context, boardID int) ([]string, error) {
	type raw struct {
		Key string `json:"key"`
	}
	vals, err := agilePages[raw](ctx, c, fmt.Sprintf("/rest/agile/1.0/board/%d/project", boardID))
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(vals))
	for i, v := range vals {
		keys[i] = v.Key
	}
	return keys, nil
}

// BoardFilter returns the id of the saved filter behind a board.
func (c *Client) BoardFilter(ctx context.Context, boardID int) (int, error) {
	var cfg struct {
		Filter struct {
			ID string `json:"id"`
		} `json:"filter"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/rest/agile/1.0/board/%d/configuration", boardID), nil, &cfg); err != nil {
		return 0, err
	}
	id, err := strconv.Atoi(cfg.Filter.ID)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("board %d: no filter in configuration", boardID)
	}
	return id, nil
}

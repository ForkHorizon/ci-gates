// The saved history of a repository: its pull requests and the commits of each.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

type pull struct {
	Number  int    `json:"number"`
	Base    string `json:"baseRefName"`
	Changed *int   `json:"changedFiles"`
	Commits struct {
		Total int `json:"totalCount"` // the list may be the last ones only
		Nodes []struct {
			Commit struct {
				OID string `json:"oid"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func readHistory(path string) ([]pull, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	lines := bufio.NewScanner(file)
	lines.Buffer(nil, 64<<20)
	var found []pull
	for lines.Scan() {
		if strings.TrimSpace(lines.Text()) == "" {
			continue
		}
		var one pull
		if err := json.Unmarshal(lines.Bytes(), &one); err != nil {
			return nil, fmt.Errorf("line %d of %s: %w", len(found)+1, path, err)
		}
		found = append(found, one)
	}
	return found, lines.Err()
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func heads(one pull, o options) []string {
	var found []string
	for _, node := range one.Commits.Nodes {
		if o.commit == "" || node.Commit.OID == o.commit {
			found = append(found, node.Commit.OID)
		}
	}
	if o.commits == "last" && o.commit == "" && len(found) > 1 {
		found = found[len(found)-1:]
	}
	return found
}

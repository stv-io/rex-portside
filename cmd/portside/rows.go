package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Row is one entry of the panel: a web server, or a crit review.
type Row struct {
	Kind    string  `json:"kind"`
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Also    []Share `json:"also"`
	*Review         // nil for a server, and then its fields are left out of the JSON
	port    int
}

// Share is another address that reaches a server: its network and its URL.
type Share [2]string

func (s Share) network() string { return s[0] }
func (s Share) url() string     { return s[1] }

// Found is what the panel shows: this tab's rows, and other tabs' reviews.
type Found struct {
	Tab    []Row `json:"tab"`
	Others []Row `json:"others"`
}

func (r Row) live() bool { return r.Review == nil || r.Waiting }

func (r Row) status(waiting string) []string {
	bits := []string{"idle", r.Age}
	if r.Waiting {
		bits[0] = waiting
	}
	if r.Unresolved > 0 {
		bits = append(bits, fmt.Sprintf("%d open", r.Unresolved))
	}
	return bits
}

func snapshot(block string) Found {
	reviews, panes := look(block)
	found := Found{Tab: []Row{}, Others: []Row{}}
	skip := map[int]bool{}
	for _, r := range reviews {
		skip[r.port] = true
		r.Also = also([]string{r.Host}, r.port)
		if r.Scope == "pane" || r.Scope == "tab" {
			found.Tab = append(found.Tab, r)
		} else {
			found.Others = append(found.Others, r)
		}
	}
	found.Tab = append(found.Tab, servers(panes, block, skip)...)
	return found
}

func itoa(n int) string { return strconv.Itoa(n) }

func lastPart(s, sep string) string { return s[strings.LastIndex(s, sep)+1:] }

package store

import "strconv"

type BacklogHumanAction struct {
	Seq     int    `json:"seq"`
	At      string `json:"at"`
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Opinion string `json:"opinion,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
	Subject string `json:"subject,omitempty"`
}

func NewBacklogHumanAction(fact Fact, kind, opinion, before, after, subject string) BacklogHumanAction {
	return BacklogHumanAction{
		Seq: fact.Seq, At: fact.At, Role: fact.Actor, Kind: kind,
		Opinion: opinion, Before: before, After: after, Subject: subject,
	}
}

func BacklogVersionSeq(seq int) string {
	if seq < 1 {
		return ""
	}
	return "#" + strconv.Itoa(seq)
}

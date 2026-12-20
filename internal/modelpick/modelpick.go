// Package modelpick chooses a chat model from a provider's model id list.
package modelpick

import (
	"sort"
	"strings"
)

var nonChat = []string{
	"embed", "rerank", "tts", "whisper", "transcri", "speech", "audio", "image", "imagen",
	"dall-e", "moderation", "guard", "ocr", "video", "veo", "aqa",
	"lyria", "music", "safety", "detector", "pii", "clip",
}

func isNonChat(id string) bool {
	lower := strings.ToLower(id)
	for _, sub := range nonChat {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func isFree(id string) bool {
	return strings.Contains(strings.ToLower(id), "free")
}

// isRouter reports whether id is a router id: its last "/"-separated segment
// is exactly "free" (case-insensitive), such as "openrouter/free".
func isRouter(id string) bool {
	lower := strings.ToLower(id)
	i := strings.LastIndex(lower, "/")
	last := lower
	if i >= 0 {
		last = lower[i+1:]
	}
	return last == "free"
}

// Pick returns the model id to use from ids, and false when none is usable.
// Non-chat and empty ids are ignored. Preference order:
//  1. the lexicographically smallest router id (last path segment is "free"),
//  2. otherwise the lexicographically smallest id containing "free",
//  3. otherwise the lexicographically smallest usable id.
func Pick(ids []string) (string, bool) {
	usable := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || isNonChat(id) {
			continue
		}
		usable = append(usable, id)
	}
	if len(usable) == 0 {
		return "", false
	}

	routers := make([]string, 0, len(usable))
	free := make([]string, 0, len(usable))
	for _, id := range usable {
		if isRouter(id) {
			routers = append(routers, id)
		}
		if isFree(id) {
			free = append(free, id)
		}
	}

	pickFrom := usable
	switch {
	case len(routers) > 0:
		pickFrom = routers
	case len(free) > 0:
		pickFrom = free
	}

	out := append([]string(nil), pickFrom...)
	sort.Strings(out)
	return out[0], true
}

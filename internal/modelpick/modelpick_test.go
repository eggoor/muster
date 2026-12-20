package modelpick

import (
	"reflect"
	"testing"
)

func TestPick(t *testing.T) {
	tests := []struct {
		name   string
		ids    []string
		want   string
		wantOK bool
	}{
		{
			name:   "empty list",
			ids:    []string{},
			want:   "",
			wantOK: false,
		},
		{
			name:   "nil list",
			ids:    nil,
			want:   "",
			wantOK: false,
		},
		{
			name:   "only embedding and audio models",
			ids:    []string{"text-embedding-3-large", "whisper-1", "tts-1", "gpt-4o-audio-preview"},
			want:   "",
			wantOK: false,
		},
		{
			name:   "free model preferred over non-free even when it sorts later",
			ids:    []string{"a-model", "z-model:free"},
			want:   "z-model:free",
			wantOK: true,
		},
		{
			name:   "smallest free id when several are free",
			ids:    []string{"mistral:free", "llama:free", "zebra:free"},
			want:   "llama:free",
			wantOK: true,
		},
		{
			name:   "no free ids returns smallest remaining id",
			ids:    []string{"gpt-4o", "claude-3", "a-model"},
			want:   "a-model",
			wantOK: true,
		},
		{
			name: "gemini style ids",
			ids: []string{
				"models/embedding-001",
				"models/gemini-3.8-flash",
				"models/imagen-4",
			},
			want:   "models/gemini-3.8-flash",
			wantOK: true,
		},
		{
			name:   "ignores empty ids",
			ids:    []string{"", "", "gpt-4o"},
			want:   "gpt-4o",
			wantOK: true,
		},
		{
			name:   "all empty",
			ids:    []string{"", ""},
			want:   "",
			wantOK: false,
		},
		{
			name: "filters non-chat categories",
			ids: []string{
				"some-rerank-model",
				"dall-e-3",
				"moderation-latest",
				"guard-model",
				"ocr-1",
				"video-gen",
				"veo-2",
				"aqa-model",
				"speech-to-text",
				"transcription-1",
				"real-chat-model",
			},
			want:   "real-chat-model",
			wantOK: true,
		},
		{
			name:   "case insensitive non-chat filtering",
			ids:    []string{"Text-EMBEDDING-3", "GPT-4O"},
			want:   "GPT-4O",
			wantOK: true,
		},
		{
			name:   "case insensitive free detection",
			ids:    []string{"B-model", "A-model:FREE"},
			want:   "A-model:FREE",
			wantOK: true,
		},
		{
			name:   "free marker anywhere in id",
			ids:    []string{"paid-model", "my-free-model", "other"},
			want:   "my-free-model",
			wantOK: true,
		},
		{
			name:   "single usable model",
			ids:    []string{"only-one"},
			want:   "only-one",
			wantOK: true,
		},
		{
			name:   "single non-chat model",
			ids:    []string{"whisper-large"},
			want:   "",
			wantOK: false,
		},
		{
			name:   "router id beats free-marked ids",
			ids:    []string{"a-model:free", "openrouter/free"},
			want:   "openrouter/free",
			wantOK: true,
		},
		{
			name:   "smallest router id when several routers",
			ids:    []string{"z-router/free", "a-router/free", "m-model:free"},
			want:   "a-router/free",
			wantOK: true,
		},
		{
			name:   "free as non-final segment is not a router but is free-marked",
			ids:    []string{"z-model", "free/model"},
			want:   "free/model",
			wantOK: true,
		},
		{
			name:   "router match is case-insensitive",
			ids:    []string{"m:free", "OpenRouter/FREE"},
			want:   "OpenRouter/FREE",
			wantOK: true,
		},
		{
			name: "skips new non-chat categories",
			ids: []string{
				"lyria-2",
				"music-gen",
				"safety-checker",
				"prompt-detector",
				"pii-filter",
				"clip-embed",
				"real-chat-model",
			},
			want:   "real-chat-model",
			wantOK: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Pick(tt.ids)
			if ok != tt.wantOK {
				t.Fatalf("Pick(%v) ok = %v, want %v (got=%q)", tt.ids, ok, tt.wantOK, got)
			}
			if got != tt.want {
				t.Fatalf("Pick(%v) = %q, want %q", tt.ids, got, tt.want)
			}
		})
	}
}

func TestPickDoesNotReorderInput(t *testing.T) {
	ids := []string{"z-model", "a-model:free", "m-model"}
	original := append([]string(nil), ids...)

	got, ok := Pick(ids)
	if !ok || got != "a-model:free" {
		t.Fatalf("Pick() = (%q, %v), want (%q, true)", got, ok, "a-model:free")
	}
	if !reflect.DeepEqual(ids, original) {
		t.Fatalf("input slice was reordered: got %v, want %v", ids, original)
	}
}

func TestPickDoesNotReorderInputWhenNoFree(t *testing.T) {
	ids := []string{"z-model", "a-model", "m-model"}
	original := append([]string(nil), ids...)

	got, ok := Pick(ids)
	if !ok || got != "a-model" {
		t.Fatalf("Pick() = (%q, %v), want (%q, true)", got, ok, "a-model")
	}
	if !reflect.DeepEqual(ids, original) {
		t.Fatalf("input slice was reordered: got %v, want %v", ids, original)
	}
}

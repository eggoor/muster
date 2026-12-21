//go:build darwin

package browser

func openCommand(url string) (string, []string) {
	return "open", []string{url}
}

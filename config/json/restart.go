package json

import "go.krak3n.dev/foundation/config"

// WithRestartOnChange asks for the program to restart when what the provider reads
// changes: the file, or the documents in the directory. It is off by default, and
// chosen in code and never by the environment or a document.
//
//	f.Config().Add(json.File("config.json", json.WithRestartOnChange()))
//
// It is [config.WithRestartOnChange], which every file provider of any format
// takes, under the name that every provider has in its own package. The provider
// then has a trigger ([FileProvider.RestartTrigger], [DirProvider.RestartTrigger]),
// which f.Config().Add and Set start before anything is read.
func WithRestartOnChange() config.FileOption {
	return config.WithRestartOnChange()
}

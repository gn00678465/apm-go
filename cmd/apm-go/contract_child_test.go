package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/selfupdate"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/version"
	"github.com/spf13/cobra"
)

const (
	contractEventsEnv  = "APM_CONTRACT_EVENTS"
	contractNetworkEnv = "APM_CONTRACT_NETWORK"
	contractStandinEnv = "APM_CONTRACT_STANDIN"
	contractBinaryEnv  = "APM_CONTRACT_BINARY"
)

const (
	standinDoctor     = "doctor"
	standinSelfUpdate = "self-update"
)

func setUpContractChild() {
	newGitPackageLoader = func(modulesDir string) resolver.PackageLoader {
		return subdirPathLoader{&gitops.RealPackageLoader{ModulesDir: modulesDir}}
	}
	http.DefaultTransport = contractTransport{refused: os.Getenv(contractNetworkEnv)}
	if path := os.Getenv(contractEventsEnv); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			panic(err)
		}
		enc := json.NewEncoder(f)
		ux.SetOutputRecorderForTest(func(e ux.OutputEvent) {
			if err := enc.Encode(e); err != nil {
				panic(err)
			}
		})
	}
	switch os.Getenv(contractStandinEnv) {
	case standinSelfUpdate:
		version.Version = "0.1.0"
		selfupdate.SetReleasesForTest("https://api.github.com", os.Getenv(contractBinaryEnv))
	case standinDoctor:
		runContractDoctor()
	}
}

func runContractDoctor() {
	ux.Init()
	root := buildRootCmd()
	for _, c := range root.Commands() {
		if c.Name() == "doctor" {
			root.RemoveCommand(c)
		}
	}
	root.AddCommand(doctorCmdWith(doctorDeps{getenv: os.Getenv, runGit: func(_ context.Context, args ...string) gitResult {
		switch strings.Join(args, " ") {
		case "--version":
			return gitResult{stdout: "git version 2.55.0\n"}
		case "ls-remote https://github.com/git/git.git HEAD":
			return gitResult{stdout: strings.Repeat("a", 40) + "\tHEAD\n"}
		}
		return gitResult{err: fmt.Errorf("unexpected git %v", args)}
	}}))
	os.Exit(runUntilInterrupted(func() (*cobra.Command, error) { return executeRoot(root, os.Args[1:]) }))
}

type contractTransport struct{ refused string }

func (c contractTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if body, ok := contractRemote()[req.URL.Scheme+"://"+req.URL.Host+req.URL.Path]; ok {
		return &http.Response{
			Status: "200 OK", StatusCode: http.StatusOK, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: req,
		}, nil
	}
	if c.refused != "" {
		if err := os.WriteFile(c.refused, []byte(req.URL.String()+"\n"), 0o600); err != nil {
			panic(err)
		}
	}
	return nil, fmt.Errorf("the contract tests are offline: %s", req.URL)
}

func contractRemote() map[string][]byte {
	const download = "https://github.com/gn00678465/apm-go/releases/download/v0.4.3/"
	asset := selfupdate.PlatformAssetName()
	binary := contractNewBinary()
	sum := sha256.Sum256(binary)
	return map[string][]byte{
		"https://api.github.com/repos/gn00678465/apm-go/releases/latest": fmt.Appendf(nil,
			`{"tag_name":"v0.4.3","assets":[{"name":%q,"size":%d,"browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q}]}`,
			asset, len(binary), download+asset, download+"SHA256SUMS"),
		download + asset:        binary,
		download + "SHA256SUMS": []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n"),
		"https://api.github.com/repos/github/awesome-copilot/contents/marketplace.json": []byte(
			`{"name":"awesome-copilot","owner":{"name":"GitHub"},"plugins":[{"name":"one","source":"./one"},{"name":"two","source":"./two"}]}`),
	}
}

func contractNewBinary() []byte { return []byte("apm-go 0.4.3\n") }

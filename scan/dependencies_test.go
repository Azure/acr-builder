// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License.

package scan

import (
	"bytes"
	"fmt"
	"log"
	"slices"
	"strings"
	"testing"

	"github.com/Azure/acr-builder/pkg/image"
)

// TestResolveDockerfileDependencies tests resolving runtime and build time dependencies from a Dockerfile.
func TestResolveDockerfileDependencies(t *testing.T) {
	ver := "2.0.6"
	buildImg := "aspnetcore-build"

	expectedRuntime := fmt.Sprintf("microsoft/aspnetcore:%s", ver)
	expectedBuildDeps := map[string]bool{
		fmt.Sprintf("microsoft/%s:%s", buildImg, ver): true,
		"imaginary/cert-generator:1.0":                true,
	}

	args := []string{fmt.Sprintf("build_image=%s", buildImg), fmt.Sprintf("build_version=%s", ver)}

	df := []byte(`# This dockerfile is just a test resource and is not buildable
ARG runtime_version="2.0.6"
FROM microsoft/aspnetcore:${runtime_version} AS base
WORKDIR /app
EXPOSE 80

FROM base AS secondary
RUN nothing

ARG build_image
ARG build_version=2.0
FROM microsoft/$build_image:$build_version AS builder
WORKDIR /src
COPY *.sln ./
COPY Web/Web.csproj Web/
RUN dotnet restore
COPY . .
WORKDIR /src/Web
RUN dotnet build -c Release -o /app

FROM builder AS publish
RUN dotnet publish -c Release -o /app

FROM imaginary/cert-generator:1.0
RUN generate-cert.sh

FROM secondary AS production
WORKDIR /app
COPY --from=publish /app .
COPY --from=3 /cert /app
ENTRYPOINT ["dotnet", "Web.dll"]`)

	runtimeDep, buildDeps, err := resolveDockerfileDependencies(bytes.NewReader(df), args, "")

	if err != nil {
		t.Errorf("Failed to resolve dependencies: %v", err)
	}

	if runtimeDep != expectedRuntime {
		t.Errorf("Unexpected runtime. Got %s, expected %s", runtimeDep, expectedRuntime)
	}

	for _, buildDep := range buildDeps {
		if ok := expectedBuildDeps[buildDep]; !ok {
			t.Errorf("Unexpected build-time dependencies. Got %v which wasn't expected", buildDep)
		}
	}
}

func TestResolveDockerfileDependencies_WithBOM(t *testing.T) {
	expectedRuntime := "scratch"
	expectedBuildDeps := map[string]bool{
		"golang:1.10-alpine": true,
	}
	df := []byte(`FROM golang:1.10-alpine AS gobuild-base
RUN apk add --no-cache \
	git \
	make

FROM gobuild-base AS base
WORKDIR /go/src/github.com/scratch/scratch
COPY . .
RUN make static && mv scratch /usr/bin/scratch

FROM scratch
COPY --from=base /usr/bin/scratch /usr/bin/scratch
ENTRYPOINT [ "scratch" ]
CMD [ ]`)
	// Prepend a UTF-8 BOM to verify parser compatibility.
	bomPrefixDockerfile := append([]byte{0xEF, 0xBB, 0xBF}, df...)
	runtimeDep, buildDeps, err := resolveDockerfileDependencies(bytes.NewReader(bomPrefixDockerfile), nil, "")
	if err != nil {
		t.Errorf("Failed to resolve dependencies: %v", err)
	}
	if runtimeDep != expectedRuntime {
		t.Errorf("Unexpected runtime. Got %s, expected %s", runtimeDep, expectedRuntime)
	}
	for _, buildDep := range buildDeps {
		if ok := expectedBuildDeps[buildDep]; !ok {
			t.Errorf("Unexpected build-time dependencies. Got %v which wasn't expected", buildDep)
		}
	}
}

func TestResolveDockerfileDependencies_WithTarget(t *testing.T) {
	expectedRuntime := "node:lts"
	expectedBuildDeps := map[string]bool{
		"scratch": true,
	}
	df := []byte(`FROM scratch AS base
	RUN ls
	FROM node:lts AS build
	RUN ls
	FROM nginx:stable AS final
	RUN ls`)
	runtimeDep, buildDeps, err := resolveDockerfileDependencies(bytes.NewReader(df), nil, "build")
	if err != nil {
		t.Errorf("Failed to resolve dependencies: %v", err)
	}
	if runtimeDep != expectedRuntime {
		t.Errorf("Unexpected runtime. Got %s, expected %s", runtimeDep, expectedRuntime)
	}
	for _, buildDep := range buildDeps {
		if ok := expectedBuildDeps[buildDep]; !ok {
			t.Errorf("Unexpected build-time dependencies. Got %v which wasn't expected", buildDep)
		}
	}
}

func TestResolveDockerfileDependencies_Syntax(t *testing.T) {
	tests := []struct {
		name       string
		dockerfile string
		buildArgs  []string
		target     string
		runtime    string
		buildtime  []string
	}{
		{
			name: "continued shell text after the final stage",
			dockerfile: `FROM alpine:3.20
RUN echo SELECT name \
	FROM users`,
			runtime: "alpine:3.20",
		},
		{
			name: "continued instruction containing FROM and ARG",
			dockerfile: `FROM golang:1.26 AS build
RUN echo select \
	FROM example \
	ARG tag=wrong
ARG tag=3.20
FROM alpine:$tag`,
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "continued FROM and ARG",
			dockerfile: `ARG repo=golang \
	tag=1.26
FROM \
	# comments are allowed between continued lines
	$repo:$tag \
	AS build
FROM alpine:3.20`,
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "heredocs",
			dockerfile: `FROM golang:1.26 AS build
RUN <<EOF
FROM run-body:1
EOF
COPY <<-"FILE" /example
	FROM copy-body:1 AS build
	FILE
FROM alpine:3.20`,
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "platform flags",
			dockerfile: `FROM --platform=$BUILDPLATFORM golang:1.26 AS build
FROM --platform=linux/amd64 alpine:3.20`,
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "target reached through an alias",
			dockerfile: `FROM --platform=linux/amd64 alpine:3.20 AS base
FROM golang:1.26 AS build
FROM base \
	AS final
FROM nginx:stable AS unused`,
			target:    "final",
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "escape directive",
			dockerfile: "# escape=`\n" + `FROM golang:1.26 AS build
WORKDIR C:\
FROM alpine:3.20`,
			runtime:   "alpine:3.20",
			buildtime: []string{"golang:1.26"},
		},
		{
			name: "build args and first ARG default take precedence",
			dockerfile: `arg repo=ignored
ARG tag="3.20"
ARG tag=ignored
from "$repo:$tag" as final`,
			buildArgs: []string{"repo=alpine"},
			runtime:   "alpine:3.20",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, buildtime, err := resolveDockerfileDependencies(strings.NewReader(test.dockerfile), test.buildArgs, test.target)
			if err != nil {
				t.Fatalf("Failed to resolve dependencies: %v", err)
			}
			if runtime != test.runtime {
				t.Errorf("Unexpected runtime. Got %q, expected %q", runtime, test.runtime)
			}
			slices.Sort(buildtime)
			if !slices.Equal(buildtime, test.buildtime) {
				t.Errorf("Unexpected build-time dependencies. Got %q, expected %q", buildtime, test.buildtime)
			}
		})
	}
}

func TestResolveDockerfileDependencies_DoesNotExposeInstructions(t *testing.T) {
	const marker = "example-marker"
	tests := []struct {
		name       string
		dockerfile string
		wantErr    string
	}{
		{"FROM without image", "FROM --platform=" + marker, "line 1"},
		{"FROM without AS", "FROM alpine " + marker, "line 1"},
		{"FROM without alias", "\nFROM " + marker + " AS", "line 2"},
		{"ARG without name", "FROM alpine\nARG", "line 2"},
		{"parser error", "FROM alpine\nENV A=1 " + marker, "line 2"},
		{"unterminated heredoc", "FROM alpine\nRUN <<EOF\n" + marker, "line 2"},
		{"no FROM", "RUN " + marker, "unexpected dockerfile format"},
		{"extra FROM operands", "FROM alpine AS final " + marker, ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			defaultOutput := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(defaultOutput)

			_, _, err := resolveDockerfileDependencies(strings.NewReader(test.dockerfile), nil, "")
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("Failed to resolve dependencies: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("Unexpected error. Got %v, expected it to contain %q", err, test.wantErr)
			}
			if output := fmt.Sprintf("%+v\n%s", err, logs.String()); strings.Contains(output, marker) {
				t.Errorf("Instruction text was exposed: %s", output)
			}
		})
	}
}

func TestCreateDockerfilePath(t *testing.T) {
	tests := []struct {
		context    string
		workDir    string
		dockerfile string
		expected   string
	}{
		// Remote context
		{"https://github.com/Azure/acr-builder.git", "", "", defaultDockerfile},
		{"https://github.com/Azure/acr-builder.git", "build", "", "build/" + defaultDockerfile},
		{"https://github.com/Azure/acr-builder.git#:foo/bar", "", "foo/bar/Dockerfile", "foo/bar/Dockerfile"},
		{"https://github.com/Azure/acr-builder.git#:foo/bar", "build", "foo/bar/Dockerfile", "build/foo/bar/Dockerfile"},

		// Local context
		{".", ".", "", defaultDockerfile},
		{"src/foo", "src/foo", "", "src/foo/" + defaultDockerfile},
		{"src/foo", "src/foo", "bar/qux/Dockerfile", "bar/qux/Dockerfile"},
	}

	for _, test := range tests {
		if actual := createDockerfilePath(test.context, test.workDir, test.dockerfile); actual != test.expected {
			t.Errorf("expected %s but got %s", test.expected, actual)
		}
	}
}

func TestNewImageReference(t *testing.T) {
	tests := []struct {
		imagePath              string
		expectedImageReference *image.Reference
	}{
		{
			"registry.hub.docker.com/library/node:16",
			&image.Reference{
				Registry:   "registry.hub.docker.com",
				Repository: "library/node",
				Tag:        "16",
				Reference:  "registry.hub.docker.com/library/node:16",
			},
		},
		{
			"library/node:16",
			&image.Reference{
				Registry:   "registry.hub.docker.com",
				Repository: "library/node",
				Tag:        "16",
				Reference:  "library/node:16",
			},
		},
		{
			"node:16",
			&image.Reference{
				Registry:   "registry.hub.docker.com",
				Repository: "library/node",
				Tag:        "16",
				Reference:  "node:16",
			},
		},
		{
			"myregistry.azurecr.io/myorg/myimage:mytag",
			&image.Reference{
				Registry:   "myregistry.azurecr.io",
				Repository: "myorg/myimage",
				Tag:        "mytag",
				Reference:  "myregistry.azurecr.io/myorg/myimage:mytag",
			},
		},
		{
			"myorg/myimage:mytag",
			&image.Reference{
				Registry:   "registry.hub.docker.com",
				Repository: "myorg/myimage",
				Tag:        "mytag",
				Reference:  "myorg/myimage:mytag",
			},
		},
		{
			"registry.hub.docker.com/myorg/myimage:mytag",
			&image.Reference{
				Registry:   "registry.hub.docker.com",
				Repository: "myorg/myimage",
				Tag:        "mytag",
				Reference:  "registry.hub.docker.com/myorg/myimage:mytag",
			},
		},
		{
			"myregistry.azurecr.io/myorg/myimage@sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			&image.Reference{
				Registry:   "myregistry.azurecr.io",
				Repository: "myorg/myimage",
				Digest:     "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
				Reference:  "myregistry.azurecr.io/myorg/myimage@sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			},
		},
		{
			"myregistry.azurecr.io/myorg/myimage:mytag@sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			&image.Reference{
				Registry:   "myregistry.azurecr.io",
				Repository: "myorg/myimage",
				Tag:        "mytag",
				Digest:     "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
				Reference:  "myregistry.azurecr.io/myorg/myimage:mytag@sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			},
		},
	}

	for _, test := range tests {
		imageReference, err := NewImageReference(test.imagePath)
		if err != nil {
			t.Errorf("Failed to get image reference: %v", err)
		} else {
			if imageReference.Registry != test.expectedImageReference.Registry {
				t.Errorf("Unexpected registry. Got %s, expected %s", imageReference.Registry, test.expectedImageReference.Registry)
			}
			if imageReference.Repository != test.expectedImageReference.Repository {
				t.Errorf("Unexpected repository. Got %s, expected %s", imageReference.Repository, test.expectedImageReference.Repository)
			}
			if imageReference.Tag != test.expectedImageReference.Tag {
				t.Errorf("Unexpected tag. Got %s, expected %s", imageReference.Tag, test.expectedImageReference.Tag)
			}
			if imageReference.Digest != test.expectedImageReference.Digest {
				t.Errorf("Unexpected digest. Got %s, expected %s", imageReference.Digest, test.expectedImageReference.Digest)
			}
			if imageReference.Reference != test.expectedImageReference.Reference {
				t.Errorf("Unexpected reference. Got %s, expected %s", imageReference.Reference, test.expectedImageReference.Reference)
			}
		}
	}
}

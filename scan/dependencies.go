// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License.

package scan

import (
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"

	"github.com/Azure/acr-builder/pkg/image"
	"github.com/Azure/acr-builder/util"
	"github.com/distribution/reference"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/pkg/errors"
)

const defaultDockerfile = "Dockerfile"

// ScanForDependencies scans for base image dependencies.
func (s *Scanner) ScanForDependencies(context string, workingDir string, dockerfile string, buildArgs []string, pushTo []string, target string) (deps []*image.Dependencies, err error) {
	dockerfilePath := createDockerfilePath(context, workingDir, dockerfile)
	file, err := os.Open(dockerfilePath)
	if err != nil {
		return deps, fmt.Errorf("error opening dockerfile: %s, error: %v", dockerfilePath, err)
	}
	defer func() { _ = file.Close() }()

	runtime, buildtime, err := resolveDockerfileDependencies(file, buildArgs, target)
	if err != nil {
		return deps, err
	}

	// Even though there's nothing to push to, we always invoke NewImageDependencies
	// TODO: refactor this in the future to take in the full list as opposed to individual
	// images.
	var currDep *image.Dependencies
	if len(pushTo) == 0 {
		currDep, err = s.NewImageDependencies("", runtime, buildtime)
		if err != nil {
			return nil, err
		}
		deps = append(deps, currDep)
	}

	for _, imageName := range pushTo {
		currDep, err = s.NewImageDependencies(imageName, runtime, buildtime)
		if err != nil {
			return nil, err
		}
		deps = append(deps, currDep)
	}

	return deps, err
}

// NewImageDependencies creates Dependencies with no references registered
func (s *Scanner) NewImageDependencies(img string, runtime string, buildtimes []string) (*image.Dependencies, error) {
	var dependencies *image.Dependencies
	if len(img) > 0 {
		imageReference, err := NewImageReference(util.NormalizeImageTag(img))
		if err != nil {
			return nil, err
		}
		dependencies = &image.Dependencies{
			Image: imageReference,
		}
	} else {
		// we allow build without pushing image to registry so the image can be empty
		dependencies = &image.Dependencies{
			Image: nil,
		}
	}

	runtimeDep, err := NewImageReference(util.NormalizeImageTag(runtime))
	if err != nil {
		return nil, err
	}
	dependencies.Runtime = runtimeDep

	dict := map[string]bool{}
	for _, buildtime := range buildtimes {
		bt := util.NormalizeImageTag(buildtime)

		// If the image is prefixed with "library/", remove it for comparisons.
		// "library/" will be added again during image reference generation.
		// This prevents duplicate dependencies when reading "library/golang" and
		// "golang" from the Dockerfile.
		bt = strings.TrimPrefix(bt, "library/")

		// If we've already processed the tag after normalization, skip dependency
		// generation. I.e., they specify "golang" and "golang:latest"
		if dict[bt] {
			continue
		}

		dict[bt] = true

		buildtimeDep, err := NewImageReference(bt)
		if err != nil {
			return nil, err
		}
		dependencies.Buildtime = append(dependencies.Buildtime, buildtimeDep)
	}
	return dependencies, nil
}

// NewImageReference parses a path of a image and creates a ImageReference object
func NewImageReference(imagePath string) (*image.Reference, error) {
	ref, err := reference.Parse(imagePath)
	if err != nil {
		return nil, errors.Wrapf(err, "Failed to parse image reference, ensure tags have a valid format: %s", imagePath)
	}
	result := &image.Reference{
		Reference: ref.String(),
	}

	if named, ok := ref.(reference.Named); ok {
		result.Registry = reference.Domain(named)

		if strings.Contains(result.Registry, ".") {
			// The domain is the registry, eg, registryname.azurecr.io
			result.Repository = reference.Path(named)
		} else {
			// DockerHub
			if result.Registry == "" {
				result.Registry = DockerHubRegistry
				result.Repository = strings.Join([]string{"library", reference.Path(named)}, "/")
			} else {
				// The domain is the DockerHub user name
				result.Registry = DockerHubRegistry
				result.Repository = strings.Join([]string{reference.Domain(named), reference.Path(named)}, "/")
			}
		}
	}
	if tagged, ok := ref.(reference.Tagged); ok {
		result.Tag = tagged.Tag()
	}
	if digested, ok := ref.(reference.Digested); ok {
		result.Digest = digested.Digest().String()
	}
	return result, nil
}

// resolveDockerfileDependencies resolves dependencies given an io.Reader for a Dockerfile.
func resolveDockerfileDependencies(r io.Reader, buildArgs []string, target string) (origin string, buildtimeDependencies []string, err error) {
	context, err := parseBuildArgs(buildArgs)
	if err != nil {
		return "", nil, err
	}
	dockerfile, err := parser.Parse(r)
	if err != nil {
		return "", nil, sanitizeParseError(err)
	}
	originLookup := map[string]string{} // given an alias, look up its origin
	allOrigins := map[string]bool{}     // set of all origins

SCAN: // label for the scan loop
	for _, node := range dockerfile.AST.Children {
		switch strings.ToUpper(node.Value) {
		case "FROM":
			operands := nodeOperands(node)
			if len(operands) == 0 {
				return "", nil, fmt.Errorf("invalid FROM instruction on line %d: missing image", node.StartLine)
			}
			imageToken := os.Expand(util.TrimQuotes(operands[0]), func(key string) string {
				return context[key]
			})
			var found bool
			origin, found = originLookup[imageToken]
			if !found {
				allOrigins[imageToken] = true
				origin = imageToken
			}

			if len(operands) > 1 {
				if len(operands) < 3 || !strings.EqualFold(operands[1], "as") {
					return "", nil, fmt.Errorf("invalid FROM instruction on line %d: expected AS followed by an alias", node.StartLine)
				}
				alias := operands[2]
				originLookup[alias] = origin
				if len(operands) > 3 {
					log.Printf("Ignoring %d extra operands in FROM instruction on line %d\n", len(operands)-3, node.StartLine)
				}

				if len(target) > 0 && target == alias {
					break SCAN
				}
			}
		case "ARG":
			operands := nodeOperands(node)
			if len(operands) == 0 {
				return "", nil, fmt.Errorf("invalid ARG instruction on line %d: missing name", node.StartLine)
			}
			for _, operand := range operands {
				varName, varValue, hasDefault := strings.Cut(operand, "=")
				if !hasDefault {
					continue
				}
				// Preserve the scanner's precedence: supplied build args, then the first default.
				if _, found := context[varName]; !found {
					context[varName] = util.TrimQuotes(varValue)
				}
			}
		}
	}

	if len(allOrigins) == 0 {
		return "", nil, errors.New("unexpected dockerfile format")
	}

	// note that origin variable now points to the runtime origin
	for terminal := range allOrigins {
		if terminal != origin {
			buildtimeDependencies = append(buildtimeDependencies, terminal)
		}
	}

	return origin, buildtimeDependencies, nil
}

func nodeOperands(node *parser.Node) []string {
	var operands []string
	for operand := node.Next; operand != nil; operand = operand.Next {
		operands = append(operands, operand.Value)
	}
	return operands
}

// sanitizeParseError keeps only the location because BuildKit's parse errors can quote the Dockerfile.
func sanitizeParseError(err error) error {
	var located *parser.LocationError
	if errors.As(err, &located) && len(located.Locations) > 0 && len(located.Locations[0]) > 0 {
		return fmt.Errorf("failed to parse dockerfile near line %d", max(located.Locations[0][0].Start.Line, 1))
	}
	return errors.New("failed to parse dockerfile")
}

func parseBuildArgs(args []string) (map[string]string, error) {
	result := map[string]string{}
	for _, assignment := range args {
		name, value, err := parseAssignment(assignment)
		if err != nil {
			return nil, err
		}
		result[name] = value
	}
	return result, nil
}

func parseAssignment(in string) (name string, value string, err error) {
	values := strings.SplitN(in, "=", 2)
	if len(values) != 2 {
		return "", "", fmt.Errorf("%s cannot be split into 2 tokens with '='", in)
	}

	return values[0], util.TrimQuotes(values[1]), nil
}

// createDockerfilePath determines where we should look for the dockerfile depending on the
// context and working directory.
func createDockerfilePath(context string, workingDir string, dockerfile string) string {
	dockerfilePath := dockerfile
	isLocalContext := util.IsLocalContext(context)

	// For local context:
	// - If the Dockerfile wasn't specified, we default its value and check for it relative to the working directory.
	// - If the Dockerfile was specified, we simply look at the provided Dockerfile's path.
	//
	// For remote context:
	// - The Dockerfile is scoped to the cloned or downloaded location and the working directory.
	//   I.e., for https://github.com/Azure/acr-builder.git#:foo/bar, which was downloaded to a directory "build",
	//   the path must be scoped to build/foo/bar/Dockerfile
	if isLocalContext && dockerfile == "" {
		dockerfilePath = path.Clean(path.Join(workingDir, defaultDockerfile))
	} else if !isLocalContext {
		if dockerfile == "" {
			dockerfile = defaultDockerfile
		}
		dockerfilePath = path.Clean(path.Join(workingDir, dockerfile))
	}

	return dockerfilePath
}

# Scanning

`acb scan` uses BuildKit to parse the entire Dockerfile into an abstract syntax tree (AST),
then resolves dependencies from top-level `FROM` and `ARG` instructions.

With `--target`, [`break SCAN`](../scan/dependencies.go#L189-L191) exits the loop after the scanner
records the target stage's base image. Later stages add no dependencies, but syntax errors in them
can still fail the initial parse.

## Examples

### Scanning a local file

```json
$ acb scan -f Dockerfile . -t scanner

Dependencies:
[
    {
        "image": {
            "registry": "registry.hub.docker.com",
            "repository": "library/scanner",
            "tag": "latest",
            "digest": "",
            "reference": "scanner:latest"
        },
        "runtime-dependency": {
            "registry": "registry.hub.docker.com",
            "repository": "library/alpine",
            "tag": "latest",
            "digest": "",
            "reference": "alpine:latest"
        },
        "buildtime-dependency": [
            {
                "registry": "registry.hub.docker.com",
                "repository": "library/golang",
                "tag": "1.10-alpine",
                "digest": "",
                "reference": "golang:1.10-alpine"
            }
        ],
        "git": {
            "git-head-revision": ""
        }
    }
]
```

### Scanning a git source

```json
$ acb scan -f Dockerfile https://github.com/Azure/acr-builder.git -t acr-builder

Dependencies:
[
    {
        "image": {
            "registry": "registry.hub.docker.com",
            "repository": "library/acr-builder",
            "tag": "latest",
            "digest": "",
            "reference": "acr-builder:latest"
        },
        "runtime-dependency": {
            "registry": "registry.hub.docker.com",
            "repository": "library/docker",
            "tag": "18.03.1-ce-git",
            "digest": "",
            "reference": "docker:18.03.1-ce-git"
        },
        "buildtime-dependency": [
            {
                "registry": "registry.hub.docker.com",
                "repository": "library/golang",
                "tag": "1.10.1-stretch",
                "digest": "",
                "reference": "golang:1.10.1-stretch"
            }
        ],
        "git": {
            "git-head-revision": "033ed90d4e0fa543c1910669dcf205578f957e85"
        }
    }
]
```

### Scanning a tar

```json
$ acb scan -f "HelloWorld/Dockerfile" "https://acrbuild.blob.core.windows.net/public/aspnetcore-helloworld.tar.gz" -t hello-world

Dependencies:
[
    {
        "image": {
            "registry": "registry.hub.docker.com",
            "repository": "library/helloworld",
            "tag": "latest",
            "digest": "",
            "reference": "helloworld:latest"
        },
        "runtime-dependency": {
            "registry": "registry.hub.docker.com",
            "repository": "microsoft/aspnetcore",
            "tag": "2.0",
            "digest": "",
            "reference": "microsoft/aspnetcore:2.0"
        },
        "buildtime-dependency": [
            {
                "registry": "registry.hub.docker.com",
                "repository": "microsoft/aspnetcore-build",
                "tag": "2.0",
                "digest": "",
                "reference": "microsoft/aspnetcore-build:2.0"
            }
        ],
        "git": {
            "git-head-revision": ""
        }
    }
]
```
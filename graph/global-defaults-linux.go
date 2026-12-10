package graph

const globalDefaultYamlLinux string = `
# Native Task aliases, use as eg. $Commit
ID: "{{.Run.ID}}"
SharedVolume: "{{.Run.SharedVolume}}"
Registry: "{{.Run.Registry}}"
RegistryName: "{{.Run.RegistryName}}"
Date: "{{.Run.Date}}"
OS: "{{.Run.OS}}"
Architecture: "{{.Run.Architecture}}"
Commit: "{{.Run.Commit}}"
Branch: "{{.Run.Branch}}"

# Default image aliases, can be used without $ directive in cmd
acr: mcr.microsoft.com/acr/acr-cli:0.22
az: mcr.microsoft.com/acr/azure-cli:ba0a6cc
bash: mcr.microsoft.com/acr/bash:ba0a6cc
curl: mcr.microsoft.com/acr/curl:ba0a6cc
cssc: mcr.microsoft.com/acr/cssc:ba0a6cc
`

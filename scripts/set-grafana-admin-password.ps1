[CmdletBinding()]
param(
    [string]$Context = 'kind-resilops',
    [string]$Namespace = 'resilops-monitoring',
    [string]$SecretName = 'grafana-admin'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if (-not (Get-Command kubectl -ErrorAction SilentlyContinue)) {
    throw 'kubectl is required to set the Grafana admin password.'
}

if ($Namespace.Length -gt 63 -or $Namespace -cnotmatch '^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$') {
    throw 'Namespace must be a valid Kubernetes DNS label of at most 63 characters.'
}
if ($SecretName.Length -gt 253 -or $SecretName -cnotmatch '^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?(?:\.[a-z0-9](?:[-a-z0-9]*[a-z0-9])?)*$') {
    throw 'Secret name must be a valid Kubernetes DNS subdomain of at most 253 characters.'
}

$contextResource = & kubectl config get-contexts $Context -o name
if ($LASTEXITCODE -ne 0) {
    throw "Failed to check whether Kubernetes context '$Context' exists."
}
if (-not $contextResource) {
    throw "Kubernetes context '$Context' does not exist. Create or select the intended local cluster first."
}

$namespaceResource = & kubectl --context $Context get namespace $Namespace --ignore-not-found -o name
if ($LASTEXITCODE -ne 0) {
    throw "Failed to check whether namespace '$Namespace' exists."
}
if (-not $namespaceResource) {
    throw "Namespace '$Namespace' does not exist. Apply deploy/00-namespace.yaml first."
}

$securePassword = Read-Host -Prompt 'Enter Grafana admin password' -AsSecureString
if ($securePassword.Length -lt 12) {
    $securePassword.Dispose()
    throw 'Grafana admin password must be at least 12 characters.'
}

$passwordPointer = [IntPtr]::Zero
$plainPassword = $null
$encodedPassword = $null
$secretManifest = $null
try {
    $passwordPointer = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($securePassword)
    $plainPassword = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($passwordPointer)
    $encodedPassword = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($plainPassword))
    $secretManifest = @"
apiVersion: v1
kind: Secret
metadata:
  name: $SecretName
  namespace: $Namespace
type: Opaque
data:
  password: $encodedPassword
"@

    $secretManifest | & kubectl --context $Context apply -f -
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to apply Secret '$SecretName' in namespace '$Namespace'."
    }
}
finally {
    if ($passwordPointer -ne [IntPtr]::Zero) {
        [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($passwordPointer)
    }
    $securePassword.Dispose()
    $plainPassword = $null
    $encodedPassword = $null
    $secretManifest = $null
}

$grafanaDeployment = & kubectl --context $Context -n $Namespace get deployment grafana --ignore-not-found -o name
if ($LASTEXITCODE -ne 0) {
    throw "Failed to check for the Grafana Deployment in namespace '$Namespace'."
}
if ($grafanaDeployment) {
    & kubectl --context $Context -n $Namespace rollout restart deployment/grafana
    if ($LASTEXITCODE -ne 0) {
        throw 'Failed to restart Grafana after updating its admin password.'
    }
    & kubectl --context $Context -n $Namespace rollout status deployment/grafana --timeout=180s
    if ($LASTEXITCODE -ne 0) {
        throw 'Grafana did not become ready after the password update.'
    }
}

Write-Host "Grafana admin password Secret '$SecretName' is set in namespace '$Namespace'."

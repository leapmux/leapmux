param(
    [Parameter(Mandatory)][string]$Package,
    [Parameter(Mandatory)][string]$Destination
)

$ErrorActionPreference = 'Stop'
# Tauri keeps the WiX binaries it used to build this MSI under LocalAppData
# (for example, tauri\WixTools-3.14.1). DTF reads the MSI file tables and
# cabinets without starting Windows Installer.
$tauriCache = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'tauri'
$requiredAssemblies = @(
    'Microsoft.Deployment.Compression.dll',
    'Microsoft.Deployment.Compression.Cab.dll',
    'Microsoft.Deployment.WindowsInstaller.dll',
    'Microsoft.Deployment.WindowsInstaller.Package.dll'
)
$wixDirs = @(Get-ChildItem -LiteralPath $tauriCache -Directory -Filter 'WixTools*' -ErrorAction SilentlyContinue |
    Where-Object {
        $dir = $_.FullName
        @($requiredAssemblies | Where-Object { Test-Path -LiteralPath (Join-Path $dir $_) -PathType Leaf }).Count -eq $requiredAssemblies.Count
    } |
    Sort-Object @{ Expression = 'LastWriteTimeUtc'; Descending = $true }, @{ Expression = 'Name'; Descending = $true })
if ($wixDirs.Count -eq 0) {
    throw "Cannot find a Tauri WiX directory containing DTF assemblies under '$tauriCache'."
}
$wix = $wixDirs[0].FullName
foreach ($assemblyName in $requiredAssemblies) {
    Add-Type -Path (Join-Path $wix $assemblyName)
}
if (!(Test-Path -LiteralPath $Package -PathType Leaf) -or !(Test-Path -LiteralPath $Destination -PathType Container)) {
    throw 'MSI extraction requires an existing package and an empty staging directory.'
}
if (Get-ChildItem -LiteralPath $Destination -Force) { throw 'The MSI staging directory already contains files.' }
$database = [Microsoft.Deployment.WindowsInstaller.Package.InstallPackage]::new(
    [IO.Path]::GetFullPath($Package), [Microsoft.Deployment.WindowsInstaller.DatabaseOpenMode]::ReadOnly
)
try {
    $database.WorkingDirectory = [IO.Path]::GetFullPath($Destination)
    $database.ExtractFiles()
} finally { $database.Dispose() }

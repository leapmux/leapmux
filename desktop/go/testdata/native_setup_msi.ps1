param(
    [Parameter(Mandatory)][string]$Package,
    [Parameter(Mandatory)][string]$Destination
)

$ErrorActionPreference = 'Stop'
# Tauri keeps the WiX binaries it used to build this MSI under LocalAppData.
# DTF reads the MSI file tables and cabinets without starting Windows Installer.
$wix = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'tauri\WixTools314'
foreach ($name in @('Compression', 'Compression.Cab', 'WindowsInstaller', 'WindowsInstaller.Package')) {
    $assembly = Join-Path $wix "Microsoft.Deployment.$name.dll"
    Add-Type -Path $assembly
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

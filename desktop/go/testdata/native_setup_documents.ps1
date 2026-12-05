param([Parameter(Mandatory)][string]$Path)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class SetupKnownFolders {
    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    public static extern int SHSetKnownFolderPath(ref Guid id, int flags, IntPtr token, string path);
}
'@
$previous = [Environment]::GetFolderPath([Environment+SpecialFolder]::MyDocuments, [Environment+SpecialFolderOption]::DoNotVerify)
if (-not [IO.Path]::IsPathFullyQualified($previous)) {
    throw "Could not determine the existing Documents path."
}
$documents = [Guid]'FDD39AD0-238F-46AF-ADB4-6C85480369C7'
$hr = [SetupKnownFolders]::SHSetKnownFolderPath([ref]$documents, 0, [IntPtr]::Zero, $Path)
if ($hr -ne 0) { [Runtime.InteropServices.Marshal]::ThrowExceptionForHR($hr) }
Write-Output $previous

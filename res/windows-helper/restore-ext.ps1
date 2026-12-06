# Fetch the exact ext Windows packages used by the Cymonkey helper projects.
# ext publishes these NuGet artifacts on GitHub; nuget.org does not carry them.
$ErrorActionPreference = 'Stop'
$feed = Join-Path ([System.IO.Path]::GetTempPath()) 'cymonkey-ext-windows-0.2.0'
New-Item -ItemType Directory -Path $feed -Force | Out-Null
$release = 'https://github.com/webong/ext/releases/download/ext-windows-v0.2.0'
$packages = @(
    @{ Name = 'Ext.Audio.Windows.0.2.0.nupkg'; Sha256 = '974310e2c397ab2ee38ec077f9182348f507bc5b74feab903d9e6401c66c6b86' },
    @{ Name = 'Ext.System.Windows.0.2.0.nupkg'; Sha256 = 'aff8d76e942b0bddb185b44e1046701648cbedb859a41f9f0e4eb6ff10122884' },
    @{ Name = 'Ext.Web.Windows.0.2.0.nupkg'; Sha256 = '54ce7a960836f0264e510ef3b4b6f97fb33b282d1c090b5b74a3e47f9cc70bdd' }
)
foreach ($package in $packages) {
    $target = Join-Path $feed $package.Name
    if (Test-Path $target) {
        $existing = (Get-FileHash -Path $target -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($existing -ne $package.Sha256) { throw "Cached ext artifact has the wrong checksum: $target" }
        continue
    }
    $download = "$target.download"
    Invoke-WebRequest -Uri "$release/$($package.Name)" -OutFile $download
    $actual = (Get-FileHash -Path $download -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $package.Sha256) { throw "Downloaded ext artifact has the wrong checksum: $($package.Name)" }
    Move-Item -Path $download -Destination $target
}
$projects = @(
    (Join-Path $PSScriptRoot 'WebView2/Cymonkey.Windows.WebView2.csproj'),
    (Join-Path $PSScriptRoot 'Media/Cymonkey.Windows.Media.csproj'),
    (Join-Path $PSScriptRoot 'Surface/Cymonkey.Windows.Surface.csproj')
)
foreach ($project in $projects) {
    dotnet restore $project --source $feed --source 'https://api.nuget.org/v3/index.json'
    if ($LASTEXITCODE -ne 0) { throw "dotnet restore failed: $project" }
}
Write-Output "Restored ext Windows helper dependencies from verified packages in $feed"

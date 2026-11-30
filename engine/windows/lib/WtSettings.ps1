# Copied unchanged from an earlier terminal kit of ours (2026-11-26).
# WtSettings.ps1 - the one writer for Windows Terminal's settings.json.
# Dot-source it, then call Save-WtSettings with the full new file text.
#
# Windows Terminal watches settings.json and hot-reloads it. A plain truncate-then-write lets it
# read the file while it is empty, and an empty settings.json is a first launch to Windows Terminal:
# it regenerates stock defaults over the customized file. Save-WtSettings therefore validates the
# text, writes a temp file in the same directory and renames it over settings.json, so a reader sees
# the old file or the new one, never an empty one. The file it replaces is kept as settings.json.bak-last.

function Get-WtSettingsPath {
    Join-Path $env:LOCALAPPDATA 'Packages\Microsoft.WindowsTerminal_8wekyb3d8bbwe\LocalState\settings.json'
}

function Save-WtSettings {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Text,
        [string]$Path = (Get-WtSettingsPath)
    )
    if ([string]::IsNullOrWhiteSpace($Text)) { throw 'Save-WtSettings: refusing to write empty settings' }
    try { $obj = $Text | ConvertFrom-Json -ErrorAction Stop } catch { throw "Save-WtSettings: new text is not valid JSON: $($_.Exception.Message)" }
    if (-not $obj.profiles) { throw 'Save-WtSettings: new text has no profiles; refusing to write' }

    $dir = Split-Path $Path
    if (Test-Path $Path) { Copy-Item $Path (Join-Path $dir 'settings.json.bak-last') -Force }

    $tmp = Join-Path $dir ('settings.json.tmp-' + [guid]::NewGuid().ToString('N'))
    [IO.File]::WriteAllText($tmp, $Text, [Text.UTF8Encoding]::new($false))
    try {
        for ($i = 1; ; $i++) {
            try {
                if ($PSVersionTable.PSVersion.Major -ge 6) { [IO.File]::Move($tmp, $Path, $true) }
                elseif (Test-Path $Path)                    { [IO.File]::Replace($tmp, $Path, [NullString]::Value) }   # $null would arrive as "" and fail
                else                                        { [IO.File]::Move($tmp, $Path) }
                break
            } catch [IO.IOException] {
                if ($i -ge 5) { throw }
                Start-Sleep -Milliseconds 200   # Windows Terminal holds the file for a moment while reading it
            }
        }
    } finally {
        if (Test-Path $tmp) { Remove-Item $tmp -Force -ErrorAction SilentlyContinue }
    }
}

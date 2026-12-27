# Tries the finished AnyInstall.exe on a real Windows: starts it the way a
# player does, installs, updates, switches, removes and undoes mods, with
# files locked by other programs and with a running game.
#
# It writes to the real user folders (Downloads, AppData) and to the
# registry, so it only runs on GitHub's throw-away computers.
param([string]$Exe = "dist\AnyInstall.exe")

$ErrorActionPreference = "Stop"
if ($env:GITHUB_ACTIONS -ne "true") { throw "This test changes the user's folders. It only runs on GitHub Actions." }

$script:failed = 0
function Check([string]$what, [bool]$ok, [string]$detail = "") {
    if ($ok) { Write-Host "  ok    $what" }
    else { $script:failed++; Write-Host "::error::$what  $detail" }
}
function Section([string]$name) { Write-Host ""; Write-Host "== $name" }

# ---------- a player's computer ----------

$downloads = Join-Path $env:USERPROFILE "Downloads"
$home7d = Join-Path $env:APPDATA "7DaysToDie"
$mc = Join-Path $env:APPDATA ".minecraft"
foreach ($p in @($home7d, $mc)) { if (Test-Path $p) { throw "$p exists already" } }

# The demo builds the example games. They are moved to the real places.
$demoRoot = Join-Path $env:TEMP "AnyInstall-Demo"
$env:ANYINSTALL_NO_BROWSER = "1"
$demo = Start-Process $Exe -ArgumentList "--demo", "--port", "47901" -PassThru
$deadline = (Get-Date).AddSeconds(30)
while (-not (Test-Path "$demoRoot\AnyInstall-Daten\instance.json") -and (Get-Date) -lt $deadline) { Start-Sleep -Milliseconds 200 }
Stop-Process -Id $demo.Id; $demo.WaitForExit()
Remove-Item Env:ANYINSTALL_NO_BROWSER
$world = "C:\Spiele äöü"
Move-Item $demoRoot $world
$vdf = "$world\Steam\steamapps\libraryfolders.vdf"
(Get-Content $vdf -Raw).Replace($demoRoot.Replace("\", "\\"), $world.Replace("\", "\\")) | Set-Content $vdf -Encoding utf8NoBOM
Move-Item "$world\AppData\7DaysToDie" $home7d
Move-Item "$world\AppData\.minecraft" $mc
New-Item -ItemType Directory -Force $downloads | Out-Null
Move-Item "$world\Downloads\*" $downloads
$documents = [Environment]::GetFolderPath("MyDocuments")
Move-Item "$world\Documents\*" $documents
New-Item -Force "HKCU:\Software\Valve\Steam" | Out-Null
Set-ItemProperty "HKCU:\Software\Valve\Steam" SteamPath "$world\Steam".Replace("\", "/")
$game7d = "$world\SteamLibrary\steamapps\common\7 Days To Die"
$gameER = "$world\Steam\steamapps\common\ELDEN RING\Game"

# The program lies in the download folder, where the browser put it.
$app = Join-Path $downloads "AnyInstall.exe"
Copy-Item $Exe $app
$data = Join-Path $downloads "AnyInstall-Daten"

# ---------- helpers ----------

$script:base = ""; $script:token = ""
function Start-App([switch]$NoWindow) {
    Remove-Item "$data\instance.json" -ErrorAction SilentlyContinue
    if ($NoWindow) { $env:ANYINSTALL_NO_BROWSER = "1" } else { Remove-Item Env:ANYINSTALL_NO_BROWSER -ErrorAction SilentlyContinue }
    $p = Start-Process $app -PassThru
    $deadline = (Get-Date).AddSeconds(30)
    while ((Get-Date) -lt $deadline) {
        if (Test-Path "$data\instance.json") {
            try { $i = Get-Content "$data\instance.json" -Raw | ConvertFrom-Json } catch { $i = $null }
            if ($i -and $i.url) { break }
        }
        Start-Sleep -Milliseconds 200
    }
    $script:base = $i.url -replace "/\?t=.*$", ""
    $script:token = $i.token
    $p
}
function Api([string]$method, [string]$path, $body = $null) {
    $a = @{ Method = $method; Uri = "$script:base$path"; Headers = @{ "X-Token" = $script:token }; SkipHttpErrorCheck = $true; TimeoutSec = 300 }
    if ($null -ne $body) { $a.Body = [Text.Encoding]::UTF8.GetBytes(($body | ConvertTo-Json -Depth 8)); $a.ContentType = "application/json" }
    $r = Invoke-WebRequest @a
    $o = [Text.Encoding]::UTF8.GetString($r.RawContentStream.ToArray()) | ConvertFrom-Json
    if ($null -eq $o) { $o = [pscustomobject]@{} }
    $o | Add-Member -Force -NotePropertyName http -NotePropertyValue ([int]$r.StatusCode)
    $o
}
function Scan([string]$game) { Api GET "/api/scan?game=$game" }
function Installed([string]$game) { @((Api GET "/api/installed?game=$game").items) }
function Install([string]$game, [string]$file) {
    $s = Scan $game
    $items = @(foreach ($it in $s.items) { if ($it.file -like $file) { foreach ($m in $it.mods) { @{ path = $it.path; key = $m.key } } } })
    Api POST "/api/install" @{ game = $game; items = $items }
}
# Every file below a folder with its content, to compare before and after.
function Snapshot([string[]]$dirs) {
    $out = foreach ($d in $dirs) {
        if (Test-Path $d) {
            Get-ChildItem $d -Recurse -Force -File | Where-Object { $_.FullName -notmatch "AnyInstall-Backup" } | ForEach-Object {
                "$($_.FullName) $((Get-FileHash -LiteralPath $_.FullName).Hash)"
            }
        }
    }
    ($out | Sort-Object) -join "`n"
}
function Same([string]$what, [string]$a, [string]$b) {
    $d = Compare-Object ($a -split "`n") ($b -split "`n") | Select-Object -First 6 | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" }
    Check $what ($a -eq $b) ($d -join " | ")
}

# The windows of a program. Dialogs with a hidden owner and a second window
# of the same program are missing in Get-Process.
Add-Type @"
using System; using System.Collections.Generic; using System.Runtime.InteropServices; using System.Text;
public static class Win {
    delegate bool EnumProc(IntPtr h, IntPtr p);
    [DllImport("user32.dll")] static extern bool EnumWindows(EnumProc f, IntPtr p);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll")] static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
    public static List<KeyValuePair<IntPtr, string>> Of(int[] pids) {
        var list = new List<KeyValuePair<IntPtr, string>>();
        EnumWindows((h, p) => {
            uint pid; GetWindowThreadProcessId(h, out pid);
            var s = new StringBuilder(300); GetWindowText(h, s, 300);
            if (IsWindowVisible(h) && s.Length > 0 && Array.IndexOf(pids, (int)pid) >= 0) list.Add(new KeyValuePair<IntPtr, string>(h, s.ToString()));
            return true;
        }, IntPtr.Zero);
        return list;
    }
    public static void Close(IntPtr h) { PostMessage(h, 0x10, IntPtr.Zero, IntPtr.Zero); }
}
"@
function Windows([string]$program) { @([Win]::Of([int[]]@(Get-Process $program -ErrorAction SilentlyContinue | ForEach-Object Id))) }

# ---------- the interface without a window ----------

Section "Start and find the games"
$p = Start-App -NoWindow
$st = Api GET "/api/state"
Check "Steam found through the registry" ($st.steam.found) ($st.steam | ConvertTo-Json -Compress)
Check "download folder" ($st.downloads -eq $downloads) $st.downloads
foreach ($g in "7dtd", "eldenring", "minecraft", "steam-892970", "steam-413150", "steam-227300") {
    $x = $st.games | Where-Object id -eq $g
    Check "found: $g" ($x -and $x.location.found) ($x | ConvertTo-Json -Compress -Depth 4)
}
Write-Host "  7dtd mods folder: $(($st.games | Where-Object id -eq '7dtd').location.modsDir)"

Section "Install and undo in every game"
foreach ($g in $st.games | Where-Object { $_.location.found }) {
    $dirs = @($home7d, $mc, "$world\Steam\steamapps\common", "$world\SteamLibrary\steamapps\common", "$documents\Euro Truck Simulator 2")
    $before = Snapshot $dirs
    $s = Scan $g.id
    $items = @(foreach ($it in $s.items) { foreach ($m in $it.mods) { if ($m.selectable -and $m.status -ne "installed" -and -not $m.variant) { @{ path = $it.path; key = $m.key } } } })
    if ($items.Count -eq 0) { Write-Host "  --    $($g.name): no downloads"; continue }
    $r = Api POST "/api/install" @{ game = $g.id; items = $items }
    Check "$($g.name): install $($items.Count) mods" ($r.http -eq 200) ($r | ConvertTo-Json -Compress -Depth 5)
    $list = Installed $g.id
    Check "$($g.name): installed list" ($list.Count -gt 0)
    foreach ($m in $list | Where-Object { $_.canToggle }) {
        $off = Api POST "/api/toggle" @{ game = $g.id; id = $m.id; on = $false }
        $now = @(Installed $g.id | Where-Object { $_.name -eq $m.name })
        Check "$($g.name): switch off $($m.name)" ($off.http -eq 200 -and $now.Count -eq 1 -and -not $now[0].enabled) "$($off | ConvertTo-Json -Compress) $($now | ConvertTo-Json -Compress -Depth 5)"
        $on = Api POST "/api/toggle" @{ game = $g.id; id = $now[0].id; on = $true }
        $now = @(Installed $g.id | Where-Object { $_.name -eq $m.name })
        Check "$($g.name): switch on $($m.name)" ($on.http -eq 200 -and $now.Count -eq 1 -and $now[0].enabled) "$($on | ConvertTo-Json -Compress) $($now | ConvertTo-Json -Compress -Depth 5)"
    }
    $u = Api POST "/api/undo" @{ game = $g.id }
    Check "$($g.name): undo" ($u.http -eq 200) ($u | ConvertTo-Json -Compress)
    Same "$($g.name): everything as before" $before (Snapshot $dirs)
}

Section "A file is open in another program"
$mods7d = ($st.games | Where-Object id -eq "7dtd").location.modsDir
$locked = Get-ChildItem $mods7d -Recurse -Filter windows.xml | Select-Object -First 1
$before = Snapshot @($home7d, $game7d)
$h = [IO.File]::Open($locked.FullName, "Open", "Read", "None")
$r = Install "7dtd" "NeuesHUD*"
$h.Close()
Check "the update stops with 'in use'" ($r.http -ne 200 -and $r.error -eq "in_use") ($r | ConvertTo-Json -Compress -Depth 5)
Same "nothing was changed" $before (Snapshot @($home7d, $game7d))
$h = [IO.File]::Open($locked.FullName, "Open", "Read", "Read")
$r = Install "7dtd" "NeuesHUD*"
$h.Close()
if ($r.http -ne 200) { Same "read lock: nothing was changed" $before (Snapshot @($home7d, $game7d)) }
$r = Install "7dtd" "NeuesHUD*"
Check "afterwards the update works" ($r.http -eq 200) ($r | ConvertTo-Json -Compress -Depth 5)
$new = Get-ChildItem $mods7d -Recurse -Filter ModInfo.xml | Where-Object { $_.Directory.Name -eq "NeuesHUD" } | Select-Object -First 1
$h = [IO.File]::Open($new.FullName, "Open", "Read", "None")
$u = Api POST "/api/undo" @{ game = "7dtd" }
$h.Close()
Write-Host "  undo with a locked file: $($u | ConvertTo-Json -Compress)"
$u2 = Api POST "/api/undo" @{ game = "7dtd" }
Write-Host "  undo again: $($u2 | ConvertTo-Json -Compress)"
Same "undo in two attempts brings everything back" $before (Snapshot @($home7d, $game7d))

Section "The folder window"
$job = Start-Job { param($u, $t) (Invoke-WebRequest -Method POST -Uri $u -Headers @{ "X-Token" = $t } -Body '{"pick":true,"title":"Ordner für Mods wählen"}' -ContentType "application/json" -SkipHttpErrorCheck).Content } -ArgumentList "$script:base/api/folders", $script:token
$deadline = (Get-Date).AddSeconds(40); $dialog = @()
while (-not $dialog.Count -and $job.State -ne "Completed" -and (Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 300
    $dialog = Windows powershell
}
Check "it appears" ($dialog.Count -gt 0)
foreach ($d in $dialog) { Write-Host "  title: $($d.Value)"; [Win]::Close($d.Key) }
$answer = $job | Wait-Job -Timeout 30 | Receive-Job
Check "closing it is no error" ("$answer" -match '"cancelled"') "$answer"
$r = Api POST "/api/folders" @{ add = "`"$world`"" }
Check "a pasted path with quotes and umlauts" ($r.http -eq 200) ($r | ConvertTo-Json -Compress)
$null = Api POST "/api/folders" @{ remove = $world }

Section "The game is running"
function With-Process([string]$path, [scriptblock]$do) {
    New-Item -ItemType Directory -Force (Split-Path $path) | Out-Null
    $old = Test-Path $path
    if ($old) { Move-Item $path "$path.bak" }
    Copy-Item "$env:SystemRoot\System32\PING.EXE" $path
    $x = Start-Process $path -ArgumentList "-n", "60", "127.0.0.1" -PassThru -WindowStyle Hidden
    try { Start-Sleep -Milliseconds 500; & $do } finally {
        Stop-Process -Id $x.Id -ErrorAction SilentlyContinue; $x.WaitForExit(); Start-Sleep -Milliseconds 300
        Remove-Item $path; if ($old) { Move-Item "$path.bak" $path }
    }
}
With-Process "$game7d\7DaysToDie.exe" {
    $r = Install "7dtd" "NeuesHUD*"
    Check "7 Days to Die: no install" ($r.error -eq "game_running") ($r | ConvertTo-Json -Compress)
    $m = Installed "7dtd" | Where-Object { $_.canToggle } | Select-Object -First 1
    $r = Api POST "/api/toggle" @{ game = "7dtd"; id = $m.id; on = $false }
    Check "7 Days to Die: no switching" ($r.error -eq "game_running") ($r | ConvertTo-Json -Compress)
}
With-Process "$gameER\eldenring.exe" {
    $r = Install "eldenring" "Seamless*"
    Check "Elden Ring: no install" ($r.error -eq "game_running") ($r | ConvertTo-Json -Compress)
}
With-Process "$world\Steam\steamapps\common\Hogwarts Legacy\Phoenix\Binaries\Win64\HogwartsLegacy.exe" {
    $r = Install "steam-990080" "Better Lumos*"
    Check "Hogwarts Legacy: program in a sub-folder" ($r.error -eq "game_running") ($r | ConvertTo-Json -Compress)
}
$javac = Get-Command javac -ErrorAction SilentlyContinue
if ($javac) {
    $jd = Join-Path $env:TEMP "mcfake"; New-Item -ItemType Directory -Force "$jd\net\minecraft\client\main" | Out-Null
    "package net.minecraft.client.main; public class Main { public static void main(String[] a) throws Exception { Thread.sleep(60000); } }" | Set-Content "$jd\net\minecraft\client\main\Main.java"
    & javac "$jd\net\minecraft\client\main\Main.java"
    $x = Start-Process java -ArgumentList "-cp", "`"$jd`"", "net.minecraft.client.main.Main", "--gameDir", "`"$mc`"" -PassThru -WindowStyle Hidden
    Start-Sleep 2
    $r = Install "minecraft" "lithium*"
    Check "Minecraft: no install" ($r.error -eq "game_running") ($r | ConvertTo-Json -Compress)
    Stop-Process -Id $x.Id; $x.WaitForExit()
    "public class Other { public static void main(String[] a) throws Exception { Thread.sleep(60000); } }" | Set-Content "$jd\Other.java"
    & javac "$jd\Other.java"
    $x = Start-Process java -ArgumentList "-cp", "`"$jd`"", "Other" -PassThru -WindowStyle Hidden
    Start-Sleep 2
    $r = Install "minecraft" "lithium*"
    Check "another Java program does not matter" ($r.http -eq 200) ($r | ConvertTo-Json -Compress)
    Stop-Process -Id $x.Id; $x.WaitForExit()
    $null = Api POST "/api/undo" @{ game = "minecraft" }
} else { Write-Host "  --    no Java on this computer" }

Section "Elden Ring: Seamless Co-op"
$launcher = Join-Path $env:TEMP "fakelauncher.exe"
@'
package main
import ("os"; "path/filepath")
func main() { d, _ := os.Getwd(); e, _ := os.Executable(); os.WriteFile(filepath.Join(filepath.Dir(e), "started.txt"), []byte(d), 0o644) }
'@ | Set-Content "$env:TEMP\fakelauncher.go"
& go build -o $launcher "$env:TEMP\fakelauncher.go"
$zipDir = Join-Path $env:TEMP "coop"; Remove-Item $zipDir -Recurse -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force "$zipDir\SeamlessCoop" | Out-Null
Copy-Item $launcher "$zipDir\ersc_launcher.exe"
"MZ" | Set-Content "$zipDir\SeamlessCoop\ersc.dll"
"[GAMEPLAY]`r`nallow_invaders = 1`r`nnew_key = 7`r`n[PASSWORD]`r`ncooppassword = `r`n" | Set-Content "$zipDir\SeamlessCoop\ersc_settings.ini"
$r = Install "eldenring" "Seamless*"
Check "install 1.8.6" ($r.http -eq 200) ($r | ConvertTo-Json -Compress -Depth 5)
$r = Api POST "/api/coop-password" @{ password = "geheim123" }
Check "set the password" ($r.http -eq 200) ($r | ConvertTo-Json -Compress)
Compress-Archive "$zipDir\*" "$downloads\Seamless Co-op v1.9.0.zip"
$r = Install "eldenring" "Seamless Co-op v1.9.0.zip"
Check "update to 1.9.0" ($r.http -eq 200) ($r | ConvertTo-Json -Compress -Depth 5)
$ini = Get-Content "$gameER\SeamlessCoop\ersc_settings.ini" -Raw
Check "the password survives the update" ($ini -match "cooppassword\s*=\s*geheim123") $ini
Check "new settings arrive" ($ini -match "new_key") $ini
$r = Api POST "/api/launch" @{ game = "eldenring" }
Start-Sleep 3
$started = Get-Content "$gameER\started.txt" -ErrorAction SilentlyContinue
Check "the green button starts ersc_launcher.exe in the game folder" ($r.http -eq 200 -and $started -eq $gameER) "$($r | ConvertTo-Json -Compress) $started"

Section "A new overhaul replaces the old one"
function New-Overhaul([string]$file, [string]$name, [string[]]$brings, [int]$minutes) {
    $fs = [IO.File]::Create($file); $z = [IO.Compression.ZipArchive]::new($fs, "Create")
    foreach ($n in @($name) + $brings) {
        $w = [IO.StreamWriter]::new($z.CreateEntry("Mods/$n/ModInfo.xml").Open()); $w.Write("<xml><Name value=`"$n`" /><DisplayName value=`"$n`" /><Version value=`"1.0`" /></xml>"); $w.Dispose()
    }
    foreach ($x in "items", "blocks", "recipes", "loot", "progression", "entityclasses", "entitygroups", "buffs", "quests") {
        $w = [IO.StreamWriter]::new($z.CreateEntry("Mods/$name/Config/$x.xml").Open()); $w.Write("<configs>" + (" " * 300KB) + "</configs>"); $w.Dispose()
    }
    $z.Dispose(); $fs.Dispose()
    (Get-Item $file).LastWriteTime = (Get-Date).AddMinutes($minutes)
}
Add-Type -AssemblyName System.IO.Compression
New-Overhaul "$downloads\AlteWelt.zip" "AlteWelt" @("0-Kern", "0-Waffen") -60
New-Overhaul "$downloads\NeueWelt.zip" "NeueWelt" @("0-Kern") 1
$start = Snapshot @($home7d, $game7d)
$r = Install "7dtd" "AlteWelt.zip"
Check "install the first one" ($r.http -eq 200 -and @($r.installed).Count -eq 3) ($r | ConvertTo-Json -Compress -Depth 5)
$before = Snapshot @($home7d, $game7d)
$small = @(Installed "7dtd").Count - 3
$ticked = @(foreach ($it in (Scan "7dtd").items) { if ($it.file -like "*Welt.zip") { foreach ($m in $it.mods) { if ($m.checked) { "$($it.file)/$($m.name)" } } } })
Check "only the new one is ticked" (($ticked | Sort-Object) -join " " -eq "NeueWelt.zip/0-Kern NeueWelt.zip/NeueWelt") ($ticked -join " ")
$h = [IO.File]::Open((Get-ChildItem $mods7d -Recurse -Filter ModInfo.xml | Where-Object { $_.Directory.Name -eq "0-Waffen" }).FullName, "Open", "Read", "None")
$r = Install "7dtd" "NeueWelt.zip"
$h.Close()
Check "it stops while a file of the old one is open" ($r.error -eq "in_use") ($r | ConvertTo-Json -Compress -Depth 5)
Same "nothing was changed" $before (Snapshot @($home7d, $game7d))
$r = Install "7dtd" "NeueWelt.zip"
Check "the old one goes with its mods" ($r.http -eq 200 -and $r.replaced.mod -eq "AlteWelt" -and $r.replaced.n -eq 3) ($r | ConvertTo-Json -Compress -Depth 5)
$names = @(Installed "7dtd" | ForEach-Object name)
Check "the other mods stay" ($names.Count -eq $small + 2 -and "NeueWelt" -in $names -and "0-Kern" -in $names -and "AlteWelt" -notin $names -and "0-Waffen" -notin $names) ($names -join ", ")
$r = Api POST "/api/undo" @{ game = "7dtd" }
Same "undo brings all of it back" $before (Snapshot @($home7d, $game7d))
$null = Install "7dtd" "NeueWelt.zip"
$kept = (Api GET "/api/installed?game=7dtd").kept
$h = [IO.File]::Open((Get-ChildItem (Split-Path $mods7d) -Recurse -Force -Filter quests.xml | Where-Object { $_.FullName -match "AnyInstall-Backup" } | Select-Object -First 1).FullName, "Open", "Read", "None")
$r = Api POST "/api/purge" @{ game = "7dtd"; id = $kept.id }
$h.Close()
$again = (Api GET "/api/installed?game=7dtd").kept
Check "its backup stays while a file in it is open" ($r.error -eq "in_use" -and @($again.names).Count -eq 3 -and $again.size -eq $kept.size) "$($r | ConvertTo-Json -Compress) $($again | ConvertTo-Json -Compress)"
$r = Api POST "/api/purge" @{ game = "7dtd"; id = $kept.id }
$left = @(Get-ChildItem (Split-Path $mods7d) -Recurse -Force -Filter quests.xml | Where-Object { $_.FullName -match "AlteWelt|AnyInstall-Backup" })
Check "its backup can be deleted" ($r.http -eq 200 -and $kept.mod -eq "AlteWelt" -and $left.Count -eq 0) "$($r | ConvertTo-Json -Compress) $($left.FullName)"
$r = Api POST "/api/undo" @{ game = "7dtd" }
$names = @(Installed "7dtd" | ForEach-Object name)
Check "undo still takes the new one out" ($r.http -eq 200 -and $names.Count -eq $small) ($names -join ", ")
Remove-Item "$downloads\AlteWelt.zip", "$downloads\NeueWelt.zip"

Section "Long paths"
$deep = "Tief/" + (("Unterordner-mit-langem-Namen-1234567890/" * 7)) + "datei.xml"
$fs = [IO.File]::Create("$downloads\Tiefer Mod.zip"); $z = [IO.Compression.ZipArchive]::new($fs, "Create")
$w = [IO.StreamWriter]::new($z.CreateEntry("Tief/ModInfo.xml").Open()); $w.Write('<xml><Name value="Tief" /><DisplayName value="Tief" /><Version value="1.0" /></xml>'); $w.Dispose()
$w = [IO.StreamWriter]::new($z.CreateEntry($deep).Open()); $w.Write("<x/>"); $w.Dispose()
$z.Dispose(); $fs.Dispose()
$r = Install "7dtd" "Tiefer Mod.zip"
Check "a path with more than 260 characters" ($r.http -eq 200) ($r | ConvertTo-Json -Compress -Depth 5)
$r = Api POST "/api/undo" @{ game = "7dtd" }
Check "and its undo" ($r.http -eq 200) ($r | ConvertTo-Json -Compress)

Section "Killed in the middle of an install"
$fs = [IO.File]::Create("$downloads\Riesenpaket.zip"); $z = [IO.Compression.ZipArchive]::new($fs, "Create")
foreach ($n in 1..3) {
    $w = [IO.StreamWriter]::new($z.CreateEntry("Riese$n/ModInfo.xml").Open()); $w.Write("<xml><Name value=`"Riese$n`" /><DisplayName value=`"Riese $n`" /><Version value=`"1.0`" /></xml>"); $w.Dispose()
    foreach ($i in 1..4000) { $w = [IO.StreamWriter]::new($z.CreateEntry("Riese$n/Config/d$i.xml").Open()); $w.Write("x" * 2000); $w.Dispose() }
}
$z.Dispose(); $fs.Dispose()
$before = Snapshot @($home7d, $game7d)
$s = Scan "7dtd"
$items = @(foreach ($it in $s.items | Where-Object file -like "Riesenpaket*") { foreach ($m in $it.mods) { @{ path = $it.path; key = $m.key } } }) + @(foreach ($it in $s.items | Where-Object file -like "NeuesHUD*") { foreach ($m in $it.mods) { @{ path = $it.path; key = $m.key } } })
[array]::Reverse($items)
$body = @{ game = "7dtd"; items = $items } | ConvertTo-Json -Depth 5
$job = Start-Job { param($u, $t, $b) try { Invoke-WebRequest -Method POST -Uri $u -Headers @{ "X-Token" = $t } -Body ([Text.Encoding]::UTF8.GetBytes($b)) -ContentType "application/json" -SkipHttpErrorCheck } catch { "cut off" } } -ArgumentList "$script:base/api/install", $script:token, $body
$deadline = (Get-Date).AddSeconds(60)
while (-not (Get-ChildItem "$mods7d\Riese*" -ErrorAction SilentlyContinue) -and (Get-Date) -lt $deadline) { Start-Sleep -Milliseconds 20 }
Stop-Process -Id $p.Id -Force; $p.WaitForExit()
$null = $job | Wait-Job | Receive-Job
$half = @(Get-ChildItem "$mods7d\Riese*" -ErrorAction SilentlyContinue).Count
Write-Host "  killed with $half of 3 big mods in place"

$p = Start-App -NoWindow
$null = Api GET "/api/installed?game=7dtd"
Same "the next start cleans up" $before (Snapshot @($home7d, $game7d))
Check "no rubbish left" (@(Get-ChildItem (Split-Path $mods7d) -Recurse -Force -Filter ".staging*" -ErrorAction SilentlyContinue).Count -eq 0)
Stop-Process -Id $p.Id; $p.WaitForExit()

# ---------- the real window ----------

Section "The window in Microsoft Edge"
$p = Start-App
Start-Sleep 12
$edge = @(Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object { $_.CommandLine -match "--app=http://127.0.0.1" })
Check "Edge opened the app window" ($edge.Count -gt 0)
$win = Windows msedge
Check "its title is 'Any Install'" ($win.Count -eq 1 -and $win[0].Value -like "*Any Install*") ($win.Value -join ", ")
Check "the program keeps running" (-not $p.HasExited)
try {
    Add-Type -AssemblyName System.Windows.Forms, System.Drawing
    $b = [Windows.Forms.Screen]::PrimaryScreen.Bounds
    $bmp = [Drawing.Bitmap]::new($b.Width, $b.Height); $gr = [Drawing.Graphics]::FromImage($bmp); $gr.CopyFromScreen($b.Location, [Drawing.Point]::Empty, $b.Size)
    New-Item -ItemType Directory -Force shots | Out-Null
    $bmp.Save((Join-Path (Get-Location) "shots\desktop.jpg"), [Drawing.Imaging.ImageFormat]::Jpeg)
    Write-Host "  screen: $($b.Width) x $($b.Height)"
} catch { Write-Host "  no screenshot: $_" }

# Start a second time: the first program shows its window again.
$p2 = Start-Process $app -PassThru
Check "a second start ends by itself" ($p2.WaitForExit(20000))
Check "the first one keeps running" (-not $p.HasExited)

# Close the window while a big install runs.
$job = Start-Job { param($u, $t, $b) try { (Invoke-WebRequest -Method POST -Uri $u -Headers @{ "X-Token" = $t } -Body ([Text.Encoding]::UTF8.GetBytes($b)) -ContentType "application/json" -SkipHttpErrorCheck).StatusCode } catch { "cut off" } } -ArgumentList "$script:base/api/install", $script:token, $body
Start-Sleep -Milliseconds 600
$win = Windows msedge
Write-Host "  windows: $($win.Value -join ', ')"
$win | ForEach-Object { [Win]::Close($_.Key) }
$code = $job | Wait-Job | Receive-Job
Check "closing the window does not stop an install" ("$code" -eq "200") "$code"
Check "afterwards the program ends by itself" ($p.WaitForExit(60000)) ((Windows msedge).Value -join ", ")
Check "all big mods are there" (@(Get-ChildItem "$mods7d\Riese*").Count -eq 3)

Section "Log"
Get-Content "$data\anyinstall.log" -Tail 40
Check "no access key in the log" (-not (Select-String -Path "$data\anyinstall.log" -Pattern "\?t=" -Quiet))

Write-Host ""
if ($script:failed) { Write-Host "::error::$($script:failed) checks failed"; exit 1 }
Write-Host "All checks passed."

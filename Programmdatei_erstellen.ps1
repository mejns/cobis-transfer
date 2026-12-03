# Erstellt fertig eingerichtete CoBiS-Programmdateien (Sender je Station, Empfänger für Ralph).
# Start über Programmdatei_erstellen.cmd. Ergebnis im Ordner Versand\.
# Das Passwort wird nur hier eingegeben, nirgends gespeichert und nur an das Programm übergeben.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$out  = Join-Path $root 'Versand'

# Hetzner-Hauptkonto: steht nur lokal in _lokal\hauptkonto.txt (nicht im öffentlichen Code).
$lokal = Join-Path $root '_lokal'
$kontoDatei = Join-Path $lokal 'hauptkonto.txt'
if (Test-Path $kontoDatei) { $hauptkonto = ('' + (Get-Content $kontoDatei -Raw)).Trim() } else { $hauptkonto = '' }
if (-not $hauptkonto) {
  $hauptkonto = (Read-Host 'Benutzername des Hetzner-Hauptkontos (z. B. u123456; wird lokal gespeichert)').Trim()
  if ($hauptkonto) { New-Item -ItemType Directory -Force $lokal | Out-Null; Set-Content -Path $kontoDatei -Value $hauptkonto -Encoding ASCII }
}

# Vorlagen: bevorzugt die veröffentlichten (unter Windows signierten) Programmdateien des
# neuesten Releases, sonst die aus dist\. Ab 0.9.2 wird für Windows eine ZIP-Datei erstellt.
$vorlageDir = Join-Path $root 'vorlage'
$mindest = [version]'0.9.2'
$ziel = @{ 'windows_amd64.exe' = 'dist\CoBiS-Sender_windows_amd64.exe'; 'darwin_arm64' = 'dist\CoBiS-Sender_darwin_arm64'; 'darwin_amd64' = 'dist\CoBiS-Sender_darwin_amd64'; 'linux_amd64' = 'dist\CoBiS-Sender_linux_amd64' }
$vorlagen = @{}
foreach ($k in $ziel.Keys) { $vorlagen[$k] = Join-Path $root $ziel[$k] }
try {
  [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
  $basis = 'https://github.com/mejns/cobis-updates/releases/latest/download/'
  $r = Invoke-WebRequest ($basis + 'manifest.json') -UseBasicParsing -TimeoutSec 20
  $txt = if ($r.Content -is [byte[]]) { [Text.Encoding]::UTF8.GetString($r.Content) } else { [string]$r.Content }
  $man = $txt | ConvertFrom-Json
  if (-not $man.version) { throw 'manifest.json unlesbar' }
  if ([version]$man.version -ge $mindest) {
    $vd = Join-Path $vorlageDir $man.version
    New-Item -ItemType Directory -Force $vd | Out-Null
    foreach ($k in $ziel.Keys) {
      $name = 'cobis_' + $k; $f = Join-Path $vd $name
      $soll = $man.files.$name
      if (-not $soll) { continue }
      if (-not (Test-Path $f) -or (Get-FileHash $f -Algorithm SHA256).Hash -ne $soll.ToUpper()) {
        Write-Host "Lade Vorlage $name (Version $($man.version)) …"
        Invoke-WebRequest ($basis + $name) -OutFile $f -UseBasicParsing -TimeoutSec 300
      }
      if ((Get-FileHash $f -Algorithm SHA256).Hash -eq $soll.ToUpper()) { $vorlagen[$k] = $f } else { Write-Host "Prüfsumme von $name stimmt nicht – nehme dist\." -ForegroundColor Yellow }
    }
    Write-Host "Vorlagen: veröffentlichte Version $($man.version)"
  } else { Write-Host "Vorlagen: dist\ (veröffentlicht ist erst $($man.version))" }
} catch { Write-Host "Vorlagen: dist\ (Download nicht möglich: $($_.Exception.Message))" -ForegroundColor Yellow }
$src = $vorlagen['windows_amd64.exe']

$stationen = [ordered]@{
  'S1'='Greifswalder Oie'; 'S2'='Mellum'; 'S3'='Geltinger Birk'; 'S4'='Helgoland'; 'S5'='Hallig Süderoog';
  'S6'='Fehmarn'; 'S7'='Dithmarscher Speicherkoog'; 'S8'='Amrum'; 'S9'='Borkum'; 'S10'='Spiekeroog';
  'S11'='Norderney'; 'S12'='Sylt Süd'; 'S13'='Skagen'; 'S14'='Nigehörn'; 'S15'='Darß'; 'S16'='Kap Arkona';
  'S17'='Hiddensee'; 'S18'='Kieler Ort'; 'S19'='Spülfelder Markgrafenheide'; 'S20'='Saaremaa';
  'S21'='St. Peter-Böhl'; 'S22'='Usedom'; 'S23'='Bottsand'; 'S25'='Trischen'; 'S26'='Husum'; 'S32'='Alfsee'
}

if (-not (Test-Path $src)) { Write-Host "Programmdatei fehlt: $src" -ForegroundColor Red; Read-Host 'Enter zum Beenden'; exit 1 }

function Passwort-Lesen($text) {
  $s = Read-Host $text -AsSecureString
  $b = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($s)
  try { [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b) } finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b) }
}

Write-Host ''
Write-Host '=== CoBiS: fertig eingerichtete Programmdatei erstellen ===' -ForegroundColor Cyan
Write-Host "Quelle: $src"
Write-Host "Ziel:   $out"

do {
  $weiter = 'j'
  Remove-Item Env:COBIS_P_SPRACHE, Env:COBIS_P_OS, Env:COBIS_P_VORLAGE, Env:COBIS_P_ANZAHL -ErrorAction SilentlyContinue
  Write-Host ''
  $wahl = Read-Host 'Für wen? [1] Station (Sender)  [2] Ralph (Empfänger, Hauptzugang)  [3] Jonas (Beobachter, Hauptzugang)'
  if ($wahl -eq '2' -or $wahl -eq '3') {
    $rolle = if ($wahl -eq '2') { 'empfaenger' } else { 'beobachter' }; $station = ''; $name = ''
    $user = Read-Host "Benutzer [Enter = $hauptkonto]"
    if (-not $user) { $user = $hauptkonto }
  } elseif ($wahl -eq '1') {
    $rolle = 'sender'
    $eingabe = (Read-Host 'Stationskürzel (z. B. S11 – bei mehreren Stationen eines Helfers: S15,S17)').ToUpper()
    $liste = @($eingabe -split '[,;+\s]+' | Where-Object { $_ } | Select-Object -Unique)
    if ($liste.Count -eq 0) { continue }
    $unbekannt = @($liste | Where-Object { -not $stationen.Contains($_) })
    if ($unbekannt.Count -gt 0) { Write-Host ("Unbekannte Station: " + ($unbekannt -join ', ')) -ForegroundColor Red; continue }
    # Sprache des Senders (kann der Helfer später in den Einstellungen ändern)
    $sp = (Read-Host 'Sprache des Programms: [1] Deutsch  [2] Englisch  (Enter = Deutsch)').Trim()
    $env:COBIS_P_SPRACHE = if ($sp -eq '2' -or $sp -match '^(en|e)') { 'en' } else { 'de' }
    Write-Host ("Sprache: " + $(if ($env:COBIS_P_SPRACHE -eq 'en') { 'Englisch' } else { 'Deutsch' }))
    # Betriebssystem des Helfers
    $bs = (Read-Host 'Betriebssystem des Helfers: [1] Windows  [2] Mac (Apple-Chip, ab 2020)  [3] Mac (Intel)  [4] Linux  (Enter = Windows)').Trim()
    $osWahl = @{ '2' = @('darwin-arm64','darwin_arm64','Mac (Apple-Chip)'); '3' = @('darwin-amd64','darwin_amd64','Mac (Intel)'); '4' = @('linux','linux_amd64','Linux') }[$bs]
    if ($osWahl) {
      $vorlage = $vorlagen[$osWahl[1]]
      if (-not (Test-Path $vorlage)) { Write-Host "Vorlage fehlt: $vorlage" -ForegroundColor Red; continue }
      $env:COBIS_P_OS = $osWahl[0]; $env:COBIS_P_VORLAGE = $vorlage
      Write-Host ("Betriebssystem: " + $osWahl[2])
    } else {
      Remove-Item Env:COBIS_P_OS -ErrorAction SilentlyContinue; Remove-Item Env:COBIS_P_VORLAGE -ErrorAction SilentlyContinue
      Write-Host 'Betriebssystem: Windows'
    }
    if ($liste.Count -gt 1) {
      # Mehrere Stationen: je Station eigenes Unterkonto
      $ok = $true; $i = 0
      foreach ($st in $liste) {
        $i++
        Write-Host ''
        Write-Host "Station $i von $($liste.Count): $st · $($stationen[$st])"
        $u = (Read-Host "  Benutzer des Unterkontos (z. B. $hauptkonto-sub2)").Trim()
        if (-not $u) { Write-Host 'Kein Benutzer angegeben.' -ForegroundColor Red; $ok = $false; break }
        $pw = Passwort-Lesen "  Passwort für $u (wird nicht angezeigt)"
        if (-not $pw) { Write-Host 'Kein Passwort angegeben.' -ForegroundColor Red; $ok = $false; break }
        Set-Item "Env:COBIS_P_STATION_$i" $st; Set-Item "Env:COBIS_P_NAME_$i" $stationen[$st]
        Set-Item "Env:COBIS_P_USER_$i" $u;   Set-Item "Env:COBIS_P_PASS_$i" $pw
        $pw = $null
      }
      if ($ok) {
        $env:COBIS_P_ANZAHL = "$($liste.Count)"; $env:COBIS_P_ROLLE = 'sender'; $env:COBIS_P_OUT = $out
        & $src --paket
        $rc = $LASTEXITCODE
      } else { $rc = 1 }
      for ($k = 1; $k -le $liste.Count; $k++) {
        foreach ($v in 'STATION','NAME','USER','PASS') { Remove-Item "Env:COBIS_P_${v}_$k" -ErrorAction SilentlyContinue }
      }
      Remove-Item Env:COBIS_P_ANZAHL -ErrorAction SilentlyContinue
      Remove-Item Env:COBIS_P_SPRACHE, Env:COBIS_P_OS, Env:COBIS_P_VORLAGE -ErrorAction SilentlyContinue
      if ($rc -eq 0) { Write-Host 'Fertig.' -ForegroundColor Green } else { Write-Host 'Nicht erstellt (siehe Meldung oben).' -ForegroundColor Red }
      $weiter = Read-Host 'Noch eine Datei erstellen? (j/n)'
      continue
    }
    $station = $liste[0]
    $name = $stationen[$station]
    Write-Host "Station: $station · $name"
    $user = (Read-Host "Benutzer des Unterkontos (z. B. $hauptkonto-sub2)").Trim()
    if (-not $user) { Write-Host 'Kein Benutzer angegeben.' -ForegroundColor Red; continue }
  } else { continue }

  $pass = Passwort-Lesen "Passwort für $user (wird nicht angezeigt)"
  if (-not $pass) { Write-Host 'Kein Passwort angegeben.' -ForegroundColor Red; continue }

  $env:COBIS_P_ROLLE = $rolle; $env:COBIS_P_USER = $user; $env:COBIS_P_PASS = $pass
  $env:COBIS_P_STATION = $station; $env:COBIS_P_NAME = $name; $env:COBIS_P_OUT = $out
  & $src --paket
  $rc = $LASTEXITCODE
  Remove-Item Env:COBIS_P_PASS -ErrorAction SilentlyContinue
  Remove-Item Env:COBIS_P_SPRACHE, Env:COBIS_P_OS, Env:COBIS_P_VORLAGE -ErrorAction SilentlyContinue
  $pass = $null
  if ($rc -eq 0) { Write-Host 'Fertig.' -ForegroundColor Green } else { Write-Host 'Nicht erstellt (siehe Meldung oben).' -ForegroundColor Red }

  $weiter = Read-Host 'Noch eine Datei erstellen? (j/n)'
} while ($weiter -match '^[jJyY]')

Write-Host ''
Write-Host "Die Dateien liegen in: $out"
Write-Host 'Per Download-Link verschicken (nicht als Mailanhang). Jede Datei enthält den Zugang ihrer Station(en).'
Write-Host 'Windows: Der Helfer öffnet die ZIP-Datei und doppelklickt auf CoBiS-Sender.exe – Entpacken ist nicht nötig.'
Read-Host 'Enter zum Beenden'

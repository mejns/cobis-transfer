# Veröffentlicht eine neue CoBiS-Transfer-Version (Start über Veroeffentlichen.cmd).
#
# 1. lädt den Quellcode über die GitHub-API nach mejns/cobis-transfer (kein git nötig)
# 2. setzt den Tag v<Version> (Version aus main.go, Kurzbeschreibung aus release_notes.txt)
# Danach baut GitHub Actions alles, schickt die Windows-Datei an SignPath (dort einmal
# „Approve“ klicken) und veröffentlicht das Update automatisch.
#
# Nie hochgeladen: _signatur, _lokal, Versand, _to_delete, dist, release, vorlage,
# Programmdateien (.exe), Archive und die alten Release-Scripts.
# Token: _signatur\github_token.txt (Zugriff auf cobis-transfer: Contents + Workflows, Lesen und Schreiben).
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$repo = 'mejns/cobis-transfer'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$api  = "https://api.github.com/repos/$repo"

function Ende($msg, $farbe = 'White') { Write-Host ''; Write-Host $msg -ForegroundColor $farbe; Read-Host 'Enter zum Schließen'; exit }

function Api($method, $url, $body = $null) {
  $p = @{ Method = $method; Uri = $url; Headers = $script:h }
  if ($null -ne $body) {
    $p.Body = [Text.Encoding]::UTF8.GetBytes(($body | ConvertTo-Json -Depth 10 -Compress))
    $p.ContentType = 'application/json; charset=utf-8'
  }
  Invoke-RestMethod @p
}

function Status($e) { try { $e.Exception.Response.StatusCode.value__ } catch { 0 } }

try {
  $tokFile = Join-Path $root '_signatur\github_token.txt'
  if (-not (Test-Path $tokFile)) { Ende "Token fehlt: $tokFile" Red }
  $script:h = @{ Authorization = 'Bearer ' + ('' + (Get-Content $tokFile -Raw)).Trim(); Accept = 'application/vnd.github+json'; 'User-Agent' = 'CoBiS-Veroeffentlichen'; 'X-GitHub-Api-Version' = '2022-11-28' }

  $main = Get-Content (Join-Path $root 'main.go') -Raw -Encoding UTF8
  if ($main -notmatch 'const appVersion = "([0-9]+\.[0-9]+\.[0-9]+)"') { Ende 'Version in main.go nicht gefunden.' Red }
  $ver = $Matches[1]; $tag = "v$ver"
  $notesFile = Join-Path $root 'release_notes.txt'
  $notes = if (Test-Path $notesFile) { ('' + (Get-Content $notesFile -Encoding UTF8 | Select-Object -First 1)).Trim() } else { '' }
  Write-Host "CoBiS-Transfer $tag veröffentlichen" -ForegroundColor Cyan
  Write-Host "  $notes"
  if ($notes -notmatch ('^' + [regex]::Escape($ver) + ':')) { Write-Host ("  Hinweis: release_notes.txt beginnt nicht mit '{0}:'." -f $ver) -ForegroundColor Yellow }

  # Nur hochladen (ohne Version) – z. B. damit GitHub zuerst die Mac-Prüfung fährt (ab 0.9.19)
  $nurPruefen = ((Read-Host 'Was tun? [1] Veröffentlichen  [2] Nur hochladen und Mac-Prüfung abwarten (Enter = 1)').Trim() -eq '2')
  # Tag schon vorhanden?
  $vorhanden = $true
  try { Api Get "$api/git/ref/tags/$tag" | Out-Null } catch { if ((Status $_) -eq 404) { $vorhanden = $false } else { throw } }
  if ($vorhanden) { Ende "Version $tag ist schon veröffentlicht. Erst die Version erhöhen (Claude)." Yellow }

  # Stand auf GitHub
  try { $head = (Api Get "$api/git/ref/heads/main").object.sha }
  catch { Ende "Repository $repo leer oder nicht erreichbar ($($_.Exception.Message)). Beim Anlegen 'Add a README file' ankreuzen; Token-Zugriff prüfen." Red }
  $alt = @{}
  $baseTree = (Api Get "$api/git/commits/$head").tree.sha
  foreach ($e in (Api Get "$api/git/trees/$($baseTree)?recursive=1").tree) { if ($e.type -eq 'blob') { $alt[$e.path] = $e.sha } }

  # Dateien sammeln – nur erlaubte Dateitypen (Positivliste), harte Sperren für Geheimes
  $ohneOrdner = '^(_signatur|_lokal|Versand|_to_delete|dist|release|vorlage)/|(^|/)\.(?!github/)[^/]+/'
  $erlaubt    = '\.(go|mod|sum|html|css|js|png|ico|md|yml|yaml|ps1|cmd|sh|txt)$|(^|/)(LICENSE|\.gitignore)$'
  $verboten   = '(^|/)(cobis-einrichtung\.json|config\.json|hauptkonto\.txt|[^/]*token[^/]*|[^/]*\.key)$|(^|/)~\$'
  $konto = ''
  $kontoDatei = Join-Path $root '_lokal\hauptkonto.txt'
  if (Test-Path $kontoDatei) { $konto = ('' + (Get-Content $kontoDatei -Raw)).Trim() }
  $sha1 = [Security.Cryptography.SHA1]::Create()
  $eintraege = @(); $neu = 0
  foreach ($f in Get-ChildItem $root -Recurse -File -Force) {
    $rel = $f.FullName.Substring($root.Length).TrimStart('\').Replace('\', '/')
    if ($rel -match $ohneOrdner -or $rel -notmatch $erlaubt -or $rel -match $verboten) { continue }
    $bytes = [IO.File]::ReadAllBytes($f.FullName)
    $text = [Text.Encoding]::UTF8.GetString($bytes)
    if ($konto -and $text.Contains($konto)) { Ende "ABBRUCH: $rel enthält den Hetzner-Kontonamen - nicht veröffentlicht." Red }
    if ($text -cmatch 'COBIS-[A-Za-z0-9_\-]{40,}' -or $text -cmatch 'gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{20,}') { Ende "ABBRUCH: $rel enthält einen Zugangscode oder Token - nicht veröffentlicht." Red }
    $kopf = [Text.Encoding]::ASCII.GetBytes("blob $($bytes.Length)`0")
    $sha = -join ($sha1.ComputeHash([byte[]]($kopf + $bytes)) | ForEach-Object { $_.ToString('x2') })
    if ($alt[$rel] -ne $sha) {
      $sha = (Api Post "$api/git/blobs" @{ content = [Convert]::ToBase64String($bytes); encoding = 'base64' }).sha
      $neu++
      Write-Host "  hochgeladen: $rel"
    }
    $mode = if ($rel -match '\.sh$') { '100755' } else { '100644' }
    $eintraege += @{ path = $rel; mode = $mode; type = 'blob'; sha = $sha }
  }
  if ($eintraege.Count -lt 10) { Ende "Nur $($eintraege.Count) Dateien gefunden – abgebrochen." Red }
  if (-not ($eintraege | Where-Object { $_.path -eq '.github/workflows/release.yml' })) { Ende 'Workflow-Datei fehlt – abgebrochen.' Red }

  $tree = (Api Post "$api/git/trees" @{ tree = $eintraege }).sha
  $commit = $head
  if ($tree -ne $baseTree) {
    $msg = if ($notes) { "Version $ver`n`n$notes" } else { "Version $ver" }
    $commit = (Api Post "$api/git/commits" @{ message = $msg; tree = $tree; parents = @($head) }).sha
    Api Patch "$api/git/refs/heads/main" @{ sha = $commit; force = $false } | Out-Null
    Write-Host "Code hochgeladen ($neu geänderte Dateien, $($eintraege.Count) insgesamt)."
  } else { Write-Host 'Code unverändert.' }

  if ($nurPruefen) {
    Write-Host ''
    Write-Host 'Nur hochgeladen – keine Version gesetzt. Haben sich Mac-Dateien geändert, prüft GitHub jetzt das Mac-Paket (ca. 5 Minuten):' -ForegroundColor Green
    Write-Host "  https://github.com/$repo/actions  (Workflow Mac-Prüfung)"
    Write-Host 'Startet dort kein neuer Lauf der Mac-Prüfung, betrifft die Änderung den Mac nicht – dann direkt [1].'
    Write-Host 'Läuft sie und ist grün, Veroeffentlichen.cmd noch einmal starten und [1] wählen.'
    Start-Process "https://github.com/$repo/actions"
    Ende 'Fertig.' Green
  }
  Api Post "$api/git/refs" @{ ref = "refs/tags/$tag"; sha = $commit } | Out-Null
  Write-Host "Tag $tag gesetzt." -ForegroundColor Green
  Write-Host ''
  Write-Host 'GitHub baut und testet jetzt (ca. 5 Minuten).'
  Write-Host 'Danach kommt die Freigabe-Anfrage von SignPath (Mail bzw. app.signpath.io) → „Approve“ klicken.'
  Write-Host 'Das Update wird dann automatisch veröffentlicht. Ablauf ansehen:'
  Write-Host "  https://github.com/$repo/actions"
  Start-Process "https://github.com/$repo/actions"
  Ende 'Fertig.' Green
}
catch { Ende "FEHLER: $($_.Exception.Message)" Red }

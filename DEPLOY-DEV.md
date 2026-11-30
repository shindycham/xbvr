# Dev-Deploy ohne Release

Jede Änderung committen und pushen – und den Container auf dem Unraid-Server
direkt aktualisieren, ohne Git-Tag, ohne GitHub-Release und ohne Image-Push.

## Prinzip

`deploy-dev.sh` läuft **auf dem Unraid-Server** und macht vier Dinge:

1. `git pull --ff-only` aus deinem Fork (der Server-Clone liegt unter
   `/mnt/user/data/development/xbvr`).
2. Baut nur die **Build-Stage** aus `Dockerfile.build` (UI + Go-Binary,
   `linux/amd64`, nativ auf dem Server).
3. Kopiert das fertige Binary in den **laufenden Container** nach
   `/usr/bin/xbvr`.
4. Startet den Container neu.

Das Image des Containers bleibt unverändert; die neue Binärdatei liegt in der
beschreibbaren Container-Schicht. Die UI ist ins Binary eingebettet, deshalb
ist damit auch das Frontend aktuell.

Die Version im UI zeigt danach `dev-<commit>` – so siehst du sofort, welcher
Stand läuft.

## Einmalige Einrichtung

Auf dem Server (Unraid-Terminal oder SSH):

```bash
cd /mnt/user/data/development/xbvr
git pull --ff-only
chmod +x deploy-dev.sh
./deploy-dev.sh
```

Das erste Mal dauert es länger (Node-/Go-Image und Build-Cache), danach
typisch 2–4 Minuten.

## Täglicher Ablauf

Auf dem Mac wie gewohnt:

```bash
git add -A && git commit -m "..." && git push
```

Dann auf dem Server:

```bash
/mnt/user/data/development/xbvr/deploy-dev.sh
```

Das Skript pullt den neuen Stand selbst – ein manuelles `git pull` auf dem
Server ist nicht nötig.

## Automatisieren (User Scripts)

Damit du nach dem Push gar nichts mehr tun musst:

1. Plugin **User Scripts** installieren (falls nicht vorhanden).
2. Neues Skript anlegen, z. B. `xbvr-dev-deploy`:

   ```bash
   #!/bin/bash
   /mnt/user/data/development/xbvr/deploy-dev.sh --if-changed
   ```

3. Zeitplan auf **Every 5 minutes** (oder `*/5 * * * *`) stellen.

`--if-changed` prüft zuerst `git fetch` und bricht ab, wenn
`origin/master` unverändert ist. Es wird also nur gebaut, wenn wirklich ein
neuer Commit gepusht wurde.

## Ein Befehl vom Mac (optional)

Wenn du deinen SSH-Key einmalig auf den Server kopierst:

```bash
ssh-copy-id -i ~/.ssh/id_ed25519.pub root@10.10.20.27
```

kannst du in der Shell auf dem Mac abkürzen:

```bash
alias xbvr-dev='ssh root@10.10.20.27 "/mnt/user/data/development/xbvr/deploy-dev.sh"'
# dann:
git push && xbvr-dev
```

## Grenzen

- **Container neu erstellen setzt das Binary zurück.** Nach „Force Update“,
  Template-Apply oder einem Neu-Anlegen des Containers läuft wieder das Binary
  aus dem Image. Einfach `deploy-dev.sh` erneut ausführen.
- **Build dauert.** Der Go-Build läuft bei jedem Deploy komplett; die
  UI- und Modul-Layer sind gecacht. Für häufigere Änderungen lohnt sich später
  ein persistenter Builder-Container mit Cache auf `/mnt/cache`.
- **`docker.img` im Blick behalten.** Die Build-Stage (`xbvr-dev-build`)
  belegt Platz. Prüfen mit `docker system df`; aufräumen mit
  `docker rmi xbvr-dev-build:latest` (der nächste Build wird dann langsamer)
  oder `docker builder prune`.
- **Der Server-Clone muss sauber sein.** Das Skript nutzt `git pull --ff-only`
  und bricht bei lokalen Änderungen ab, statt sie zu überschreiben.
- **Läuft nur auf amd64.** Der Server baut native; ein ARM-Unraid braucht
  `--platform linux/arm64` und etwas andere Pfade.

## Prüfen

Nach dem Deploy:

```bash
docker logs --tail 30 xbvr
```

Erwartet: `SQLite journal mode: WAL` und in der UI die Version `dev-<commit>`.

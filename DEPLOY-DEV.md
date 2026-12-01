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

Wenn der Speicher knapp wird, kann `--prune` ergänzt werden:

```bash
/mnt/user/data/development/xbvr/deploy-dev.sh --if-changed --prune
```

Das räumt nach jedem erfolgreichen Build den Docker-Build-Cache auf. Der
nächste Build wird dadurch langsamer, weil der Cache neu aufgebaut werden muss.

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
- **`docker.img` im Blick behalten.** Jeder Build belegt Platz; Details und
  Aufräumoptionen stehen unter [Speicher aufräumen](#speicher-aufräumen).
- **Der Server-Clone muss sauber sein.** Das Skript nutzt `git pull --ff-only`
  und bricht bei lokalen Änderungen ab, statt sie zu überschreiben.
- **Läuft nur auf amd64.** Der Server baut native; ein ARM-Unraid braucht
  `--platform linux/arm64` und etwas andere Pfade.

## Speicher aufräumen

Jeder Deploy baut wieder auf dem Tag `xbvr-dev-build:latest`. Docker verschiebt
den Tag auf das neue Image; das alte Image wird dabei **nicht** automatisch
gelöscht, sondern bleibt als verwaistes Image liegen. Zusätzlich wächst der
Build-Cache von Docker, der gar kein Image ist und deshalb von
`docker image prune` allein nicht erfasst wird.

`deploy-dev.sh` räumt deshalb nach jedem erfolgreichen Build das **vorherige**
`xbvr-dev-build`-Image weg. Der laufende Container und sein Image bleiben
unberührt.

Für den Build-Cache und ältere verwaiste Images gibt es zwei Optionen:

```bash
# Nach einem erfolgreichen Deploy zusätzlich aufräumen:
./deploy-dev.sh --prune

# Nur aufräumen, ohne zu bauen oder zu deployen:
./deploy-dev.sh --clean
```

`--clean` entfernt zusätzlich das aktuelle `xbvr-dev-build:latest`-Image. Der
nächste Deploy baut dann mit kaltem Cache und dauert länger, dafür ist der
Platz wirklich frei.

Wichtig:

- `docker builder prune` betrifft den **gesamten** Docker-Build-Cache auf dem
  Server, nicht nur xbvr. Andere Projekte verlieren ihren Cache ebenfalls.
- `docker image prune -a` löscht zusätzlich ungenutzte Basis-Images wie
  `golang:1.25-bookworm` und `node:24-bookworm`; der nächste Build lädt sie
  erneut herunter. Das Skript verwendet deshalb nur `docker image prune -f`
  (nur verwaiste Images).
- Aktuellen Verbrauch anzeigen:

  ```bash
  docker system df
  ```

## Prüfen

Nach dem Deploy:

```bash
docker logs --tail 30 xbvr
```

Erwartet: `SQLite journal mode: WAL` und in der UI die Version `dev-<commit>`.

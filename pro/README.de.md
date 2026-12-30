# Enterprise Wiki Pro

Die Pro-Plugins von Enterprise Wiki. Jedes Plugin liegt in `pro/plugins/<id>/` mit eigenem Go-Modul, Manifest, Oberfläche, Übersetzungen (Deutsch und Englisch), Dokumentation, Tests und Fallen.

- **Nur SDK-Plugins:** Ein Pro-Plugin nutzt nur das SDK des Wikis (`sdk/`), nie die Pakete des Kerns. Der Kern nutzt nie etwas aus `pro/` und kompiliert es nie mit. `go run ./tools/procheck` prüft beides, im Precheck und in der CI.
- **Prüfung:** `tests/pro/test.sh pro` baut jedes Plugin gegen das SDK desselben Commits und führt gofmt, go vet, den Race-Detector, gosec, `ewiki-plugin lint --strict --license LicenseRef-Enterprise-Wiki-Pro` (die Pro-Lizenz des Plugins selbst; seine Bestandteile bleiben freizügig) und `ewiki-plugin test` aus. Der Precheck und der CI-Job *Pro plugins* rufen es auf.
- **In einem Wiki:** `tests/pro/wiki.sh pro` richtet ein frisches Wiki ein, startet jedes Plugin in seinem Entwicklungsmodus mit den Freigaben seines Manifests und lässt die Tests des Plugins mit dem Build-Tag `wiki` dagegen laufen. Der Precheck (Teil `go`) und der CI-Job *Pro plugins* führen es aus.
- **Lizenz:** Der Code in `pro/` ist quelloffen, aber nicht Open Source, und steht unter eigener Lizenz ([`LICENSE`](LICENSE)); der Rest des Repositorys behält seine Lizenzen. Was ein Pro-Plugin nutzt und mit ausliefert, steht wie alles andere, was das Wiki ausliefert, unter einer freizügigen Lizenz.
- **Beiträge:** Es gilt dieselbe CLA wie für den Rest des Repositorys.

English: [README.md](README.md).

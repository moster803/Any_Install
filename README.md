# Any Install

**Mods installieren, ohne sich mit Ordnern herumzuschlagen.** Any Install findet
heruntergeladene Mods im Download-Ordner und packt sie automatisch an die richtige
Stelle im Spiel. Es erkennt deine Steam-Spiele von selbst und zeigt nur die, bei denen
es sicher weiß, wohin Mods gehören. Eine einzige Datei, keine Installation, läuft unter
Windows und Linux.

![Neue Mods](docs/bilder/app-2-neue-mods.png)

Drei Spiele kennt Any Install besonders gut:

| Spiel | Was Any Install kann |
|---|---|
| **7 Days to Die** (Steam) | Mods (Ordner mit `ModInfo.xml`) richtig entpacken, egal wie das Archiv gebaut ist. Updates erkennen, falsch entpackte Mods reparieren, Hinweis bei Mods mit eigenem Code (EAC). Ein neues **Overhaul** ersetzt das alte samt allen Mods, die es mitgebracht hat. |
| **Elden Ring** (Steam) | **Seamless Co-op** installieren und das gemeinsame Passwort setzen, das Passwort bleibt bei Updates erhalten. Dazu der Elden Mod Loader und DLL-Mods. Mods für Mod Engine 2 oder me3 (Mod Engine 3) werden erkannt, aber noch nicht installiert. |
| **Minecraft Java** | `.jar`-Mods, Ressourcenpakete und Shader. Prüft, ob Mod-Loader und Minecraft-Version passen, und richtet **Fabric mit einem Klick** ein, auch für eine zweite Minecraft-Version. Gemacht für den offiziellen Minecraft Launcher. Ordner von Prism Launcher, MultiMC oder CurseForge kannst du in der Spielauswahl über **„Anderen Ordner wählen“** nehmen, den Mod-Loader richtest du dann aber dort ein. |

## Alle anderen Steam-Spiele

Any Install schaut sich jedes installierte Steam-Spiel an. Ein Spiel erscheint in der
Auswahl, wenn es eindeutig erkennbar Mods lädt:

| Erkannt an | Mods kommen nach | Zum Beispiel |
|---|---|---|
| **BepInEx** ist installiert | `BepInEx/plugins` (Thunderstore-Pakete werden richtig aufgeteilt) | Lethal Company, Valheim, Risk of Rain 2 |
| **MelonLoader** ist installiert | `Mods` | viele Unity-Spiele |
| **Unreal Engine** ohne Anti-Cheat | `<Spiel>/Content/Paks/~mods`, jeder Mod in einem eigenen Ordner | Hogwarts Legacy, Palworld, Black Myth: Wukong |
| Das Spiel hat einen eigenen **Mods-Ordner** | `Mods` | Kenshi, Darkest Dungeon |

Für einige beliebte Spiele gibt es feste Regeln:

| Spiel | Was passiert |
|---|---|
| **Stardew Valley** | Mods mit `manifest.json` nach `Mods`, auch mehrere Mods in einem Download. Fehlt SMAPI, gibt es den Link dazu. |
| **RimWorld** | Mods mit `About/About.xml` nach `Mods` |
| **Mount & Blade II: Bannerlord** | Module mit `SubModule.xml` nach `Modules` |
| **Euro Truck Simulator 2**, **American Truck Simulator** | `.scs`-Dateien nach `Dokumente/<Spiel>/mod` (unter Linux `~/.local/share/<Spiel>/mod`, auch mit Steam als Flatpak oder Snap) |
| **Die Sims 4** | `.package`- und `.ts4script`-Dateien nach `Dokumente/Electronic Arts/Die Sims 4/Mods`, im Ordner der Sprache, in der das Spiel läuft |
| **Cyberpunk 2077** | Mods mit `archive`, `bin`, `r6`, `red4ext` … ins Spielverzeichnis. Any Install merkt sich jede Datei, so lässt sich der Mod als Ganzes aus- und einschalten. Mods für REDmod (Ordner `mods` mit `info.json`) kann es noch nicht installieren. |
| **Valheim**, **Lethal Company**, **Risk of Rain 2** | erscheinen auch ohne BepInEx, mit Link zum passenden BepInEx-Paket. Das Paket installiert Any Install wie einen Mod. |

**Bei diesen Spielen weiß Any Install nicht, welcher Download zu welchem Spiel gehört.**
Deshalb ist dort nichts vorab angehakt: Du hakst an, was du für das Spiel heruntergeladen
hast. Downloads, die eindeutig zu einem anderen Spiel gehören (etwa ein Stardew-Mod),
tauchen gar nicht erst auf. Nur bei eindeutigen Mods wie denen für Stardew Valley,
RimWorld, Bannerlord, Sims 4 oder Cyberpunk ist der Haken schon gesetzt.

**Bewusst nicht dabei** (sie erscheinen ausgegraut mit Begründung):

- Skyrim, Fallout, Starfield, Baldur's Gate 3, Divinity: Original Sin 2: Mods brauchen eine
  Ladereihenfolge. Dafür gibt es Vortex oder Mod Organizer 2.
- The Witcher 3, GTA V, Satisfactory, tModLoader, Slay the Spire: Mods brauchen eigene Werkzeuge.
- Factorio, Cities: Skylines II, Stellaris, Hearts of Iron IV, Crusader Kings III,
  Europa Universalis IV: Mods kommen am besten direkt über das Spiel.
- Unreal-Spiele mit Anti-Cheat (Sperr-Risiko) oder mit signierten Spieldateien (Mods würden
  nicht geladen). Spiele ohne erkennbaren Mod-Ordner erscheinen ebenfalls nicht.

**Linux mit Proton:** Mod-Loader wie BepInEx brauchen dort eine Startoption. Any Install
zeigt sie an, mit Knopf zum Kopieren, z. B. `WINEDLLOVERRIDES="winhttp=n,b" %command%`.

![Automatisch erkannt](docs/bilder/app-7-automatisch-erkannt.png)

## So geht's

1. Mod ganz normal herunterladen, zum Beispiel von Nexus Mods, Modrinth oder CurseForge. **Nicht entpacken.**
2. **Any Install** starten. Beim ersten Mal das Spiel auswählen.
3. Die neuen Mods sind schon angehakt. Auf **„Mods installieren“** klicken, fertig.

Fehlt eine Datei in der Liste, zieh sie einfach ins Fenster oder tippe auf „Datei auswählen“.
Das geht auch mit einzelnen Mod-Dateien wie `.pak`, `.scs` oder `.package`. Mit dem **×** nimmst
du sie wieder aus der Liste.
Pakete mit vielen Mods (z. B. Overhauls wie War3zuk AIO) erscheinen als ein Eintrag. Über
„Mods anzeigen“ lassen sich einzelne Mods daraus abwählen. Bietet ein Download mehrere
Varianten desselben Mods an (z. B. „Large“ und „Small“), hakst du die an, die du haben willst.
Was schon installiert ist, ist nicht angehakt, lässt sich aber noch einmal installieren.

| | |
|---|---|
| ![Spielauswahl](docs/bilder/app-1-spielauswahl.png) | ![Fertig](docs/bilder/app-4-fertig.png) |
| ![Seamless Co-op](docs/bilder/app-5-elden-ring-coop.png) | ![Meine Mods](docs/bilder/app-3-meine-mods-reparieren.png) |

## Herunterladen und starten

Die fertigen Dateien gibt es auf der [Releases-Seite](../../releases).

**Windows (auch ROG Ally):** `AnyInstall.exe` herunterladen und doppelklicken. Dabei erscheint
meistens ein blaues Fenster: **„Der Computer wurde durch Windows geschützt“**. So geht es weiter:

1. Auf **„Weitere Informationen“** klicken (der kleine Text unter der Meldung).
2. Unten auf **„Trotzdem ausführen“** klicken.

Schon der Browser kann beim Herunterladen warnen. In Edge dann neben der Datei auf „…“ klicken und
auswählen, dass du sie behalten willst.

- **Was das Fenster bedeutet:** Windows kennt die Datei noch nicht. Any Install hat keine
  bezahlte Signatur. Das Fenster ist **kein Virenfund**. Meldet dagegen dein Virenschutz einen
  Fund, starte die Datei nicht und frag nach.
- **Es kann bei jeder neuen Version wiederkommen**, weil jede neue Datei für Windows wieder
  unbekannt ist.
- **Es gibt keinen Knopf „Trotzdem ausführen“?** Dann ist wahrscheinlich die *Intelligente
  App-Steuerung* (Smart App Control) von Windows 11 eingeschaltet. Sie kann das Programm ganz
  blockieren, eine Ausnahme für einzelne Programme gibt es dort nicht.
- **Lade Any Install nur von der [Releases-Seite](../../releases) hier herunter**, nicht von
  anderen Seiten. Der Quellcode liegt offen, und die Datei wird von GitHub Actions direkt aus
  diesem Code gebaut.

**Linux:** `AnyInstall-linux-x86_64` herunterladen, ausführbar machen und starten:

```sh
chmod +x AnyInstall-linux-x86_64
./AnyInstall-linux-x86_64
```

Das Fenster ist ein App-Fenster von Microsoft Edge (unter Windows immer vorhanden) bzw.
Chromium/Chrome unter Linux. Ohne diese Browser öffnet sich der Standardbrowser.
Schließt du das Fenster, beendet sich Any Install von selbst. Eine laufende Installation
bringt es vorher zu Ende.

### Ausprobieren ohne die Spiele

```sh
./AnyInstall-linux-x86_64 --demo     # Windows: AnyInstall.exe --demo
```

Der Demo-Modus baut einen erfundenen Computer mit Steam, den drei Spielen, ein paar
weiteren (Valheim, Stardew Valley, Hogwarts Legacy, ETS2, Skyrim) und einem
Download-Ordner voller Beispiel-Mods in einem Temp-Ordner. An echten Spielen wird dabei nichts verändert.

## Wohin kommen die Mods?

Die drei Spiele mit Spezial-Unterstützung (die anderen stehen oben):

| Spiel | Ziel |
|---|---|
| 7 Days to Die | `%APPDATA%\7DaysToDie\Mods`. Das ist der Ordner, den das Spiel seit Version 1.0 bevorzugt. Mods im alten `Mods`-Ordner im Spielverzeichnis werden weiter erkannt und dort aktualisiert. Linux: `~/.local/share/7DaysToDie/Mods`. Ist in Steam Proton eingestellt, läuft die Windows-Version, und die Mods kommen in den Proton-Ordner `steamapps/compatdata/251570/pfx/drive_c/users/steamuser/AppData/Roaming/7DaysToDie/Mods`. Das erkennt Any Install selbst. |
| Elden Ring | `ELDEN RING\Game` (Seamless Co-op, Mod Loader) und `ELDEN RING\Game\mods` (DLL-Mods) |
| Minecraft Java | `%APPDATA%\.minecraft\mods`, `resourcepacks`, `shaderpacks` (Linux: `~/.minecraft`) |

Steam wird automatisch gefunden, mit allen Spielebibliotheken auf allen Laufwerken.
Ein Spiel in einem ungewöhnlichen Ordner kann man in der Spielauswahl selbst wählen: über
**„Ordner wählen“** oder, wenn schon einer gefunden wurde, über **„Anderen Ordner wählen“**.

## Sicherheit

- **Installieren, Entfernen und Reparieren lassen sich rückgängig machen.** Bevor etwas ersetzt
  oder gelöscht wird, kommt es in den Ordner `AnyInstall-Backup` beim Spiel. Die letzten
  10 Änderungen pro Spiel werden aufbewahrt. Ein altes Overhaul kann dort viele Gigabyte belegen: Unter
  „Meine Mods“ steht dann, wie viel es ist, mit dem Knopf **„Endgültig löschen“**.
- **„Rückgängig“ wirft nichts weg, was du seitdem geändert hast.** Hast du zum Beispiel eine
  Einstellungsdatei des Mods bearbeitet, liegt sie danach in `AnyInstall-Backup/bin`. Dort bleiben
  die letzten 5 solcher Fälle liegen.
- **Geht mittendrin der PC aus**, setzt Any Install die angefangene Änderung beim nächsten Start
  von selbst zurück.
- **Bei großen Mods** prüft Any Install vor dem Installieren, ob genug Platz frei ist, und zeigt
  dabei an, wie weit es ist.
- **Ohne „Rückgängig“** sind nur zwei Dinge: die Fabric-Einrichtung (das neue Profil kannst du
  im Minecraft Launcher löschen, und von der Profil-Datei des Launchers bleibt eine Kopie daneben
  liegen) und das Co-op-Passwort (trag einfach wieder das alte ein).
- **Ausschalten statt löschen:** Ausgeschaltete Mods landen in `Mods_disabled`. Bei Minecraft und
  beim Elden Mod Loader bekommt die Datei die Endung `.disabled`. Mit einem Klick sind sie wieder da.
- Läuft das Spiel noch, wird nichts verändert, auch nicht beim Ein- und Ausschalten von Mods.
  Das gilt auch für Minecraft.
- Archive mit Pfaden, die aus dem Zielordner ausbrechen wollen, werden nicht entpackt.
  Any Install braucht keine Admin-Rechte.
- **Any Install startet nichts von selbst.** Nur wenn du auf den grünen Start-Knopf drückst, startet
  es das Spiel. Bei Elden Ring mit Seamless Co-op ist das unter Windows die Datei
  `ersc_launcher.exe` aus dem heruntergeladenen Mod. Mods können Programme von anderen Leuten
  enthalten: Lade sie nur von der offiziellen Seite des Mods herunter.
- Downloads mit Programmen (`.exe`, `.bat`, `.msi` …) werden bei den automatisch erkannten
  Spielen nicht installiert. Bei Spielen mit Anti-Cheat warnt Any Install vor dem Sperr-Risiko.
- Internet ist nur für die Fabric-Einrichtung nötig. Es werden keine Daten gesammelt.

Einstellungen und eine Protokolldatei (`anyinstall.log`, hilfreich bei Problemen) liegen
im Ordner `AnyInstall-Daten` neben der Programmdatei.

## Spiel stürzt mit Mods ab?

- **Passt die Mod-Version zum Spiel?** Die Spielversion steht im Hauptmenü. Große Mods wie Overhauls
  gibt es für jede Spielversion einzeln. Pakete mit kompletter Spielkopie für einen Mod-Launcher passen
  nur zu der Spielversion, die im Paket steckt. Any Install weist darauf hin.
- **Overhauls für 7 Days to Die** (zum Beispiel War3zuk AIO oder The Wasteland) brauchen meist eine
  neue Welt, und zwei zusammen laufen nicht. Installierst du ein neues, entfernt Any Install das alte
  von selbst, mit allen Mods, die es mitgebracht hat. Deine Spielstände und deine übrigen Mods bleiben.
  Vorher steht in der Liste, was wegkommt, und „Rückgängig“ holt alles zurück. Was zum alten Overhaul
  gehört, erkennt Any Install an dessen Download. Hast du das alte mit Any Install 0.3.0, von Hand oder
  vor mehr als zehn Änderungen installiert und liegt der Download nicht mehr da, können auch eigene
  Mods dabei sein. Dann steht das dabei, und du siehst mit einem Klick die ganze Liste. Liegt im Paket noch ein eigener Installer (`.bat`), starte ihn nicht zusätzlich:
  Er kann den ganzen `Mods`-Ordner löschen.
- **7 Days to Die:** Mods mit eigenem Code laufen nur ohne EAC (Easy Anti-Cheat). Fragt Steam beim
  Starten, wähle den Eintrag mit „without EAC“ (ohne EAC). Fragt Steam nicht: in der Steam-Bibliothek
  Rechtsklick auf das Spiel → *Eigenschaften → Allgemein* und dort in der Auswahlliste den Eintrag
  mit „without EAC“ wählen.
- **7 Days to Die unter Linux:** Große Mods werden für die Windows-Version gemacht. Läuft das Spiel
  nicht stabil, in Steam unter *Eigenschaften → Kompatibilität* Proton einstellen, das Spiel einmal
  starten und die Mods mit Any Install neu installieren.
- Einzelne Mods lassen sich unter „Meine Mods“ ausschalten. So findet man heraus, welcher Mod schuld ist.

## Zusammen spielen

- **Elden Ring:** Beide brauchen dieselbe Seamless-Co-op-Version und dasselbe Passwort.
  Unter Windows startet ihr über den grünen Knopf in Any Install (oder `ersc_launcher.exe`), nicht
  über Steam. Unter Linux braucht Steam dafür eine Startoption. Any Install zeigt sie an, mit Knopf
  zum Kopieren.
- **Elden Ring normal online spielen:** Schalte vorher den Elden Mod Loader unter „Meine Mods“ aus.
  Geh mit Mods nie normal online, sonst droht eine Sperre.
- **Minecraft:** Alle brauchen dieselbe Minecraft-Version und dieselben Mods. Für eine eigene
  Welt übers Internet ohne Server hilft der Mod [e4mc](https://modrinth.com/mod/e4mc).
- **7 Days to Die:** Wer hostet, braucht alle Mods. Mitspieler brauchen die Mods mit eigenem
  Code oder eigenen Modellen. Am einfachsten haben alle dieselben Mods.

## Selbst bauen

Benötigt [Go](https://go.dev) 1.27 oder neuer.

```sh
go test ./...            # Tests
go run . --demo          # starten im Demo-Modus
node scripts/ui-check.mjs  # Oberfläche im Browser prüfen (braucht Node und Playwright)
scripts/build.sh v0.1.0  # Windows- und Linux-Datei nach dist/
```

Bei jedem Push baut GitHub Actions beide Dateien. **Neue Version veröffentlichen:** in der Datei
`VERSION` die Nummer erhöhen (z. B. `v0.2.0`) und nach `main` mergen. GitHub legt dann die
Release-Seite mit `AnyInstall.exe` und der Linux-Datei an.

Aufbau:

- `internal/steam`: Steam, Bibliotheken (`libraryfolders.vdf`) und Spiele (`appmanifest_*.acf`) finden
- `internal/archive`: zip, 7z, rar, jar und Ordner lesen und sicher entpacken
- `internal/games`: was ein Mod pro Spiel ist und wohin er gehört. `detect.go` erkennt
  Mod-Systeme, `generic*.go` installiert für sie, `profiles.go` enthält die Regeln für
  bestimmte Spiele und die Liste der abgelehnten Spiele.
- `internal/install`: Installieren mit Sicherung, Rückgängig
- `internal/server`, `web/`: lokale Oberfläche (nur über `127.0.0.1` und mit Zufalls-Token erreichbar)
- `docs/PLAN.md`: der ursprüngliche Plan mit Entwürfen

Schrift: [Atkinson Hyperlegible](https://brailleinstitute.org/freefont) (SIL Open Font License, siehe `web/fonts/OFL.txt`).

---

## English

Any Install finds mods in your download folder and installs them in the right place:
7 Days to Die, Elden Ring (Seamless Co-op with password, Elden Mod Loader, DLL mods) and
Minecraft Java (mods, resource packs, shaders, one-click Fabric setup). It also detects
other Steam games by their mod system (BepInEx, MelonLoader, Unreal Engine paks, a Mods
folder) and knows the rules of Stardew Valley, RimWorld, Bannerlord, Euro Truck Simulator 2,
American Truck Simulator, The Sims 4 and Cyberpunk 2077. Games that need load orders or
special tools (Skyrim, Fallout, Baldur's Gate 3, The Witcher 3 …) are deliberately left
to real mod managers, and Unreal games with anti-cheat are not touched. It is a single
portable file for Windows and Linux with a German and English interface. Installing,
removing and repairing mods is backed up and can be undone. Try it without the games:
`AnyInstall --demo`.

**Windows shows a blue window** (“Windows protected your PC”)? Click **“More info”**, then
**“Run anyway”**. It means that Windows does not know the file yet, because Any Install has no
paid signature. It is not a virus alert, and it can come back with every new version. If
Smart App Control is turned on in Windows 11, there is no such button and the program may be
blocked. Only download Any Install from the [releases page](../../releases) of this repository.

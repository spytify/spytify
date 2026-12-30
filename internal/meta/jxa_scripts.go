package meta

// pollScript runs inside osascript as JavaScript for Automation. It polls
// the player's scripting interface (current track, player state, player
// position, sound volume) and prints one JSON line per poll. The volume is
// read only with an item loaded: a player with none reports 0. Asking whether the player
// runs never launches it; nothing else is asked unless it runs.
const pollScript = `
ObjC.import('Foundation');
function out(o) {
  $.NSFileHandle.fileHandleWithStandardOutput.writeData($(JSON.stringify(o) + "\n").dataUsingEncoding($.NSUTF8StringEncoding));
}
function get(f) { try { return f(); } catch (e) { return null; } }
function track(p) {
  return {
    id: p.id === undefined || p.id === null ? null : String(p.id),
    name: p.name || "",
    artist: p.artist || "",
    album: p.album || "",
    albumArtist: p.albumArtist || "",
    duration: typeof p.duration === "number" ? p.duration : null,
    trackNumber: p.trackNumber || 0,
    discNumber: p.discNumber || 0,
    year: typeof p.year === "number" ? p.year : 0,
    artworkUrl: p.artworkUrl || "",
    url: p.url || ""
  };
}
// fields reads the track one property at a time, for players whose
// dictionary does not answer "properties" of the current track.
function fields(t) {
  const p = {};
  ["id", "name", "artist", "album", "albumArtist", "duration", "trackNumber", "discNumber", "year", "artworkUrl", "url"].forEach(function (k) {
    const v = get(() => t[k]());
    if (v !== null) { p[k] = v; }
  });
  return p;
}
function run(argv) {
  const spec = argv[0];
  const interval = parseFloat(argv[1] || "0.25");
  let app = null;
  let wholeRecord = true;
  let lastID = null, last = null;
  while (true) {
    // Application() throws while the player is not installed; try again.
    app = app || get(() => Application(spec));
    if (!app || !get(() => app.running())) { out({running: false}); delay(interval); continue; }
    let state = null, error = "";
    try { state = String(app.playerState()); } catch (e) { error = String(e); }
    let current = null;
    if (wholeRecord) {
      const props = get(() => app.currentTrack.properties());
      if (props) { current = track(props); } else { wholeRecord = false; }
    }
    if (!wholeRecord) {
      // One event per poll for the id; the rest only when it changes.
      const id = get(() => app.currentTrack.id());
      if (id === null) {
        lastID = null; last = null;
      } else if (String(id) !== lastID || !last) {
        last = track(fields(app.currentTrack));
        lastID = String(id);
      }
      current = last;
    }
    const volume = current ? get(() => app.soundVolume()) : null;
    out({running: true, state: state || "", position: get(() => app.playerPosition()), track: current, volume: volume, error: error});
    delay(interval);
  }
}
`

// controlScript runs one command against the player.
const controlScript = `
function run(argv) {
  const app = Application(argv[0]);
  if (!app.running()) { throw new Error("player not running"); }
  switch (argv[1]) {
    case "volume": {
      // A player with no item loaded says 0, whatever its volume: none is
      // known then.
      let loaded = false;
      try { loaded = app.currentTrack.id() !== null; } catch (e) {}
      return loaded ? String(app.soundVolume()) : "none";
    }
    case "restart": {
      // A player may echo the new position, then carry on where it was:
      // read it back twice, and try again. The result is where it is.
      let at = 0;
      for (let i = 0; i < 3; i++) {
        app.playerPosition = 0;
        delay(0.5);
        const soon = Number(app.playerPosition());
        delay(0.5);
        at = Number(app.playerPosition());
        if (soon < 2 && at < 3) { break; }
      }
      return String(at);
    }
    case "setvolume": app.soundVolume = parseInt(argv[2], 10); return "";
    default: app[argv[1]](); return "";
  }
}
`

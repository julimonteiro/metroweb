'use strict';
// Bridge to the Android app: reports the player to window.MetroNative (the WebView has no
// navigator.mediaSession) and takes notification / headset controls back. Does nothing elsewhere.
(() => {
  const host = window.MetroNative;
  if (!host) return;

  const secs = d => String(d || '').split(':').reduce((a, x) => a * 60 + (Number(x) || 0), 0);
  let sentTrack = '', sentState = '', sentAt = 0;

  function status() {
    if (audio.error) return audio.paused ? 'paused' : 'buffering'; // app.js retries or skips
    if (audio.paused || audio.ended) return 'paused';
    return audio.readyState < 3 ? 'buffering' : 'playing';
  }

  function report(force) {
    const t = cur();
    if (!t || !audio.getAttribute('src')) {
      if (sentState !== 'stopped') host.state('stopped', 0, 0, 1);
      sentState = 'stopped'; sentTrack = '';
      return;
    }
    const info = [t.id, t.title || '', t.artist || '', t.album || '', t.thumb ? new URL(img(t.thumb), location.href).href : ''];
    const key = info.join('\n');
    if (key !== sentTrack) { sentTrack = key; force = true; host.track(...info); }
    const s = status(), now = Date.now();
    if (!force && s === sentState && now - sentAt < 5000) return;
    sentState = s; sentAt = now;
    const d = isFinite(audio.duration) && audio.duration > 0 ? audio.duration : secs(t.duration);
    host.state(s, Math.round(audio.currentTime * 1000), Math.round(d * 1000), audio.playbackRate || 1);
  }

  for (const e of ['loadstart', 'emptied', 'play', 'playing', 'waiting', 'seeked', 'ratechange', 'durationchange'])
    audio.addEventListener(e, () => report(true));
  // at the end of a song 'pause' comes before 'ended'; app.js starts the next one on 'ended',
  // so only look after that, and never report a false pause between tracks
  audio.addEventListener('pause', () => { if (!audio.ended) report(true); });
  audio.addEventListener('ended', () => report(true));
  audio.addEventListener('error', () => { report(true); setTimeout(() => { if (audio.error) { sentState = 'paused'; host.state('paused', 0, 0, 1); } }, 5000); });
  audio.addEventListener('timeupdate', () => report(false));
  document.addEventListener('mw:now', () => report(false));

  const play = () => { if (audio.getAttribute('src')) audio.play().catch(e => console.warn(e)); else toggle(); };
  window.metroNative = {
    play,
    pause: () => audio.pause(),
    next: () => next(),
    prev: () => prev(),
    seek: ms => { audio.currentTime = ms / 1000; },
    // the back button: close an overlay first; true when there was one
    back: () => {
      if (document.querySelector('#sheet.on')) { closeSheet(); return true; }
      if (document.querySelector('#fp.open')) { closeFp(); return true; }
      return false;
    },
  };
  report(true);
})();

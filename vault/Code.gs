// PrintLink vault — keeps the GitHub key inside Google and relays requests.
// Deploy as Web app: Execute as "Me", Who has access "Anyone".
var MAX_B64 = 30 * 1024 * 1024; // ~22 MB files
var PATH_OK = /^(groups\/[a-z0-9]{8}\/(group\.json|devices\/[a-z0-9]{6,20}\.json|requests\/([a-z0-9]{6,20}\.json|\.keep)|jobs\/[a-z0-9]{6,20}\/([A-Za-z0-9-]{6,40}\.bin|\.keep)|status\/[A-Za-z0-9-]{6,40}\.json)|devices\/[a-z0-9]{6,20}\.json|inbox\/[a-z0-9]{6,20}\/([A-Za-z0-9-]{6,40}\.bin|\.keep))$/;
var DIR_OK = /^(groups\/[a-z0-9]{8}\/(devices|requests|jobs\/[a-z0-9]{6,20})|inbox\/[a-z0-9]{6,20})$/;

function doGet() { return out({ ok: true, app: 'PrintLink' }); }

function doPost(e) {
  try {
    var r = JSON.parse(e.postData.contents);
    var P = PropertiesService.getScriptProperties();
    if (r.op === 'ping') return out({ ok: true, ready: !!P.getProperty('GH_TOKEN') });
    if (r.op === 'setkey') { // one-time: only while no key is stored
      if (P.getProperty('GH_TOKEN')) return out({ code: 403, error: 'already set' });
      P.setProperties({ GH_TOKEN: r.token, GH_REPO: r.repo });
      return out({ ok: true });
    }
    var path = String(r.path || '');
    if (r.op === 'list') {
      if (!DIR_OK.test(path)) return out({ code: 400, error: 'bad dir' });
      return out(list(path));
    }
    if (!PATH_OK.test(path)) return out({ code: 400, error: 'bad path' });
    if (r.op === 'get') return out(getFile(path));
    if (r.op === 'put') {
      if (!r.content || r.content.length > MAX_B64) return out({ code: 413, error: 'too large' });
      return out(write('PUT', path, { message: 'pl', content: r.content, sha: r.sha || undefined }));
    }
    if (r.op === 'del') return out(write('DELETE', path, { message: 'pl', sha: r.sha }));
    return out({ code: 400, error: 'bad op' });
  } catch (err) {
    return out({ code: 500, error: String(err) });
  }
}

function out(o) { return ContentService.createTextOutput(JSON.stringify(o)).setMimeType(ContentService.MimeType.JSON); }

function gh(method, path, body) {
  var P = PropertiesService.getScriptProperties();
  var opt = { method: method, muteHttpExceptions: true, contentType: 'application/json',
    headers: { Authorization: 'Bearer ' + P.getProperty('GH_TOKEN'), Accept: 'application/vnd.github+json', 'X-GitHub-Api-Version': '2022-11-28' } };
  if (body) opt.payload = JSON.stringify(body);
  return UrlFetchApp.fetch('https://api.github.com/repos/' + P.getProperty('GH_REPO') + '/contents/' + path, opt);
}

function parentOf(path) { return path.substring(0, path.lastIndexOf('/')); }

// Directory listings are served from cache; writes through this script keep the cache correct,
// so idle polling never reaches GitHub.
function list(dir) {
  var C = CacheService.getScriptCache(), k = 'L:' + dir, hit = C.get(k);
  if (hit) return JSON.parse(hit);
  var res = gh('GET', dir), code = res.getResponseCode(), o;
  if (code === 404) o = { entries: [] };
  else if (code >= 300) return { code: code, error: res.getContentText().slice(0, 200) };
  else o = { entries: JSON.parse(res.getContentText()).map(function (x) { return { name: x.name, path: x.path, sha: x.sha, size: x.size }; }) };
  C.put(k, JSON.stringify(o), 21600);
  return o;
}

function getFile(path) {
  var C = CacheService.getScriptCache(), k = 'F:' + path, hit = C.get(k);
  if (hit) return JSON.parse(hit);
  var res = gh('GET', path), code = res.getResponseCode();
  if (code === 404) { var nf = { code: 404 }; C.put(k, JSON.stringify(nf), 21600); return nf; }
  if (code >= 300) return { code: code, error: res.getContentText().slice(0, 200) };
  var j = JSON.parse(res.getContentText()), content = (j.content || '').replace(/\n/g, '');
  if (!content && j.size > 0) { // large file: fetch raw
    var raw = UrlFetchApp.fetch(j.download_url, { muteHttpExceptions: true });
    content = Utilities.base64Encode(raw.getBlob().getBytes());
  }
  var o = { sha: j.sha, content: content };
  var s = JSON.stringify(o);
  if (s.length < 90000) C.put(k, s, 21600);
  return o;
}

function write(method, path, body) {
  var lock = LockService.getScriptLock();
  lock.waitLock(20000);
  try {
    var res = gh(method, path, body), code = res.getResponseCode();
    var C = CacheService.getScriptCache();
    C.removeAll(['F:' + path, 'L:' + parentOf(path)]);
    if (code === 404 && method === 'DELETE') return { ok: true };
    if (code >= 300) return { code: code, error: res.getContentText().slice(0, 200) };
    return { ok: true };
  } finally { lock.releaseLock(); }
}

// Time trigger (every 6 h): squash history so deleted jobs do not pile up.
function squash() {
  var P = PropertiesService.getScriptProperties(), repo = P.getProperty('GH_REPO');
  var h = { Authorization: 'Bearer ' + P.getProperty('GH_TOKEN'), Accept: 'application/vnd.github+json' };
  var info = JSON.parse(UrlFetchApp.fetch('https://api.github.com/repos/' + repo, { headers: h }).getContentText());
  var br = info.default_branch || 'main';
  var c = JSON.parse(UrlFetchApp.fetch('https://api.github.com/repos/' + repo + '/commits/' + br, { headers: h }).getContentText());
  if (!c.parents || !c.parents.length) return;
  var nc = JSON.parse(UrlFetchApp.fetch('https://api.github.com/repos/' + repo + '/git/commits', { method: 'post', headers: h, contentType: 'application/json',
    payload: JSON.stringify({ message: 'PrintLink cleanup', tree: c.commit.tree.sha, parents: [] }) }).getContentText());
  UrlFetchApp.fetch('https://api.github.com/repos/' + repo + '/git/refs/heads/' + br, { method: 'patch', headers: h, contentType: 'application/json',
    payload: JSON.stringify({ sha: nc.sha, force: true }) });
}

function installTrigger() {
  ScriptApp.getProjectTriggers().forEach(function (t) { ScriptApp.deleteTrigger(t); });
  ScriptApp.newTrigger('squash').timeBased().everyHours(6).create();
}

// Validates the URL in the environment variable named by argv[2] with the same
// WHATWG parser npm and Playwright use, and prints scheme, host, host[:port],
// host[:port]/path/ and the normalized URL, one per line, for mirror.sh.
const name = process.argv[2];
const raw = process.env[name] ?? '';

function fail(message) {
  process.stderr.write(`${name} ${message}\n`);
  process.exit(2);
}

if (/\s/.test(raw)) fail('must not contain whitespace');
if (raw.includes('\\')) fail('must not contain backslashes');
if (!/^https?:\/\/[^/?#]/i.test(raw)) fail('must use http:// or https:// with a non-empty host');
let url;
try {
  url = new URL(raw);
} catch {
  fail('must be a valid URL');
}
if (url.username || url.password || raw.replace(/^[a-z]+:\/\//i, '').split(/[/?#]/)[0].includes('@')) {
  fail('must not contain embedded credentials');
}
if (/[?#]/.test(raw)) fail('must not contain query strings or fragments');

const host = url.hostname.toLowerCase().replace(/\.+$/, '');
url.pathname = url.pathname.replace(/\/+$/, '') + '/';
const authority = url.port ? `${host}:${url.port}` : host;
process.stdout.write([url.protocol.slice(0, -1), host, authority, url.host + url.pathname, url.href].join('\n') + '\n');

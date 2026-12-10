// The Login / Dashboard button. It starts as Login, which is right for
// anyone the app cannot vouch for, and becomes Dashboard when the app says
// there is a session. The app answers only for the origin it was told to
// trust (MINIKLOUD_SITE_ORIGIN), and only when the site and the app are on
// the same site (for example minikloud.example.com and app.example.com),
// because the session cookie is not sent across sites.
;(function () {
  var app = ((window.MINIKLOUD || {}).appUrl || '').replace(/\/+$/, '')
  var button = document.getElementById('account')
  if (!button || !app) return

  function show(state) {
    button.dataset.state = state
    button.textContent = state === 'dashboard' ? 'Dashboard' : 'Login'
    button.href = state === 'dashboard' ? app + '/' : app + '/login'
  }
  show('login')

  fetch(app + '/api/auth/me', { credentials: 'include', headers: { Accept: 'application/json' } })
    .then(function (r) {
      if (r.ok) show('dashboard')
    })
    .catch(function () {
      // Unreachable, or not allowed to ask: stay on Login.
    })
})()

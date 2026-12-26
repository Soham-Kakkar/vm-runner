// Sign-in state shared by every page: who is logged in, sign-out, and a
// fetch that handles expired logins.
// JWTs stay in the HttpOnly cookie. Only public profile data enters JavaScript.
window.vmrunnerAuth = (() => {
  const request = window.fetch.bind(window);
  const auth = { user: null };

  function showError(message) {
    const render = () => {
      let banner = document.getElementById('auth-error');
      if (!banner) {
        banner = document.createElement('p');
        banner.id = 'auth-error';
        banner.className = 'danger';
        banner.setAttribute('role', 'alert');
        document.body.prepend(banner);
      }
      banner.textContent = message;
    };
    if (document.body) render();
    else document.addEventListener('DOMContentLoaded', render, { once: true });
  }

  auth.fetch = async (url, options = {}) => {
    try {
      const response = await request(url, { ...options, credentials: 'same-origin' });
      if (response.status === 401 && !String(url).includes('/api/auth/')) {
        auth.user = null;
        window.location.replace('/login/');
      }
      return response;
    } catch (error) {
      showError('Unable to reach the server. Please try again.');
      throw error;
    }
  };

  auth.ready = (async () => {
    try {
      const response = await request('/api/auth/me', { credentials: 'same-origin', cache: 'no-store' });
      if (response.ok) auth.user = await response.json();
      else if (response.status !== 401) showError('Sign-in is temporarily unavailable. Please try again later.');
      const path = window.location.pathname;
      const protectedPage = ['/dashboard', '/maker', '/ctf'].some(prefix => path === prefix || path.startsWith(`${prefix}/`));
      if (response.status === 401 && protectedPage) window.location.replace('/login/');
      return auth.user;
    } catch {
      showError('Unable to reach the server. Please try again.');
      return null;
    }
  })();
  return auth;
})();

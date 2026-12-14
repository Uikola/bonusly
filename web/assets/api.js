// Shared client of the Bonusly Mini Apps (owner panel and staff scanner).
(function (global) {
  'use strict';

  // The tenant slug is the path segment right after /app: /app/<slug>/<app>/.
  var SLUG = (location.pathname.split('/')[2] || '').toLowerCase();

  var tg = global.Telegram ? global.Telegram.WebApp : null;

  function headers(body) {
    var h = { 'X-Telegram-Init-Data': tg ? tg.initData : '' };
    if (body && !(body instanceof FormData)) h['Content-Type'] = 'application/json';
    return h;
  }

  // request calls the tenant API and rejects with an Error carrying the
  // API error code (err.code) and HTTP status (err.status).
  function request(method, path, body) {
    return fetch('/api/' + SLUG + path, {
      method: method,
      headers: headers(body),
      body: body ? (body instanceof FormData ? body : JSON.stringify(body)) : undefined,
    }).then(function (res) {
      if (res.status === 204) return null;
      return res.json().then(function (data) {
        if (!res.ok) {
          var err = new Error((data && data.message) || 'Что-то пошло не так');
          err.code = data && data.error;
          err.status = res.status;
          throw err;
        }
        return data;
      });
    }).catch(function (err) {
      if (err instanceof Error) throw err;
      var network = new Error('Нет связи с сервером. Проверьте интернет.');
      network.code = 'network';
      throw network;
    });
  }

  // extractCode turns a QR payload (a deep link or a bare code) into a code.
  function extractCode(raw) {
    var s = String(raw || '').trim();
    var m = /start=([^&#]+)/i.exec(s);
    if (m) s = m[1];
    try { s = decodeURIComponent(s); } catch (e) { /* keep as is */ }
    return s.toUpperCase();
  }

  // compressImage scales an image file down to maxSide and re-encodes it as
  // JPEG, so a phone camera shot fits the upload limit.
  function compressImage(file, maxSide) {
    maxSide = maxSide || 1600;
    return new Promise(function (resolve, reject) {
      var url = URL.createObjectURL(file);
      var img = new Image();
      img.onload = function () {
        var scale = Math.min(1, maxSide / Math.max(img.width, img.height));
        var canvas = document.createElement('canvas');
        canvas.width = Math.round(img.width * scale);
        canvas.height = Math.round(img.height * scale);
        canvas.getContext('2d').drawImage(img, 0, 0, canvas.width, canvas.height);
        URL.revokeObjectURL(url);
        canvas.toBlob(function (blob) {
          if (blob) resolve(blob); else reject(new Error('Не удалось обработать фото'));
        }, 'image/jpeg', 0.85);
      };
      img.onerror = function () {
        URL.revokeObjectURL(url);
        reject(new Error('Это не изображение'));
      };
      img.src = url;
    });
  }

  function plural(n, one, few, many) {
    var m10 = n % 10, m100 = n % 100;
    if (m10 === 1 && m100 !== 11) return one;
    if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return few;
    return many === undefined ? one : many;
  }

  function points(n) {
    return n + ' ' + plural(n, 'балл', 'балла', 'баллов');
  }

  function formatDate(iso) {
    if (!iso) return '—';
    var d = new Date(iso);
    if (isNaN(d)) return iso;
    return d.toLocaleDateString('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric' });
  }

  // describe renders an API error for a person; session problems get a hint.
  function describe(err) {
    if (err && err.code === 'unauthorized') return 'Сессия истекла. Закройте и откройте приложение заново.';
    if (err && err.code === 'not_a_member') return 'Вы не сотрудник этого заведения.';
    return (err && err.message) || 'Что-то пошло не так';
  }

  function haptic(kind) {
    if (!tg || !tg.HapticFeedback) return;
    try {
      if (kind === 'error') tg.HapticFeedback.notificationOccurred('error');
      else if (kind === 'warning') tg.HapticFeedback.notificationOccurred('warning');
      else tg.HapticFeedback.notificationOccurred('success');
    } catch (e) { /* haptics are optional */ }
  }

  global.Bonusly = {
    slug: SLUG,
    tg: tg,
    get: function (p) { return request('GET', p); },
    post: function (p, b) { return request('POST', p, b); },
    patch: function (p, b) { return request('PATCH', p, b); },
    del: function (p) { return request('DELETE', p); },
    upload: function (p, formData) { return request('POST', p, formData); },
    extractCode: extractCode,
    compressImage: compressImage,
    plural: plural,
    points: points,
    formatDate: formatDate,
    describe: describe,
    haptic: haptic,
  };
})(window);

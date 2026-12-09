document.querySelectorAll('[data-account-password]').forEach((button) => {
  const input = document.getElementById(button.getAttribute('aria-controls'));
  if (!input) return;

  button.addEventListener('click', () => {
    const show = input.type === 'password';
    input.type = show ? 'text' : 'password';
    const icon = button.querySelector('i');
    if (icon) {
      icon.className = `bi ${show ? 'bi-eye-slash' : 'bi-eye'}`;
    } else {
      button.textContent = show ? 'Sembunyikan' : 'Tampilkan';
    }
    button.setAttribute('aria-label', show ? 'Sembunyikan password' : 'Tampilkan password');
    button.setAttribute('aria-pressed', String(show));
  });
});

document.querySelectorAll('form[data-account-confirm]').forEach((form) => {
  form.addEventListener('submit', (event) => {
    if (!window.confirm(form.dataset.accountConfirm)) event.preventDefault();
  });
});

for (const input of document.querySelectorAll("input.auto-submit, select.auto-submit") || []) {
  input.onchange = (e) => e.target.form.submit();
}

const themeButtons = document.querySelectorAll("[data-theme]");

function setTheme(theme) {
  const dark = theme === "dark" ||
    (theme === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches);

  document.documentElement.classList.toggle("dark", dark);
  localStorage.setItem("theme", theme);

  for (const button of themeButtons) {
    button.classList.toggle("font-bold", button.dataset.theme === theme);
  }
}

for (const button of themeButtons) {
  button.onclick = () => setTheme(button.dataset.theme);
}

setTheme(localStorage.getItem("theme") || "system");

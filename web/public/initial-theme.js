(() => {
  const theme = localStorage.getItem("theme");
  document.documentElement.dataset.theme =
    theme === "dark" ||
    (theme !== "light" && matchMedia("(prefers-color-scheme: dark)").matches)
      ? "dark"
      : "light";
})();

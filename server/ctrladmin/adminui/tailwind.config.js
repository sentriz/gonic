/** @type {import('tailwindcss').Config} */
module.exports = {
  content: ["*.tmpl", "**/*.tmpl"],
  darkMode: "media",
  theme: {
    screens: {
      sm: "100%",
      md: `870px`,
    },
    fontFamily: {
      mono: ["Inconsolata", "monospace"],
    },
    extend: {
      colors: {
        gray: {
          50: "rgb(var(--color-gray-50) / <alpha-value>)",
          100: "rgb(var(--color-gray-100) / <alpha-value>)",
          200: "rgb(var(--color-gray-200) / <alpha-value>)",
          300: "rgb(var(--color-gray-300) / <alpha-value>)",
          400: "rgb(var(--color-gray-400) / <alpha-value>)",
          500: "rgb(var(--color-gray-500) / <alpha-value>)",
          600: "rgb(var(--color-gray-600) / <alpha-value>)",
          700: "rgb(var(--color-gray-700) / <alpha-value>)",
          800: "rgb(var(--color-gray-800) / <alpha-value>)",
          900: "rgb(var(--color-gray-900) / <alpha-value>)",
          950: "rgb(var(--color-gray-950) / <alpha-value>)",
        },
        surface: {
          50: "rgb(var(--color-surface-50) / <alpha-value>)",
          100: "rgb(var(--color-surface-100) / <alpha-value>)",
          800: "rgb(var(--color-surface-800) / <alpha-value>)",
          900: "rgb(var(--color-surface-900) / <alpha-value>)",
        },
        border: {
          300: "rgb(var(--color-border-300) / <alpha-value>)",
          400: "rgb(var(--color-border-400) / <alpha-value>)",
          600: "rgb(var(--color-border-600) / <alpha-value>)",
          700: "rgb(var(--color-border-700) / <alpha-value>)",
        },
      },
    },
  },
};

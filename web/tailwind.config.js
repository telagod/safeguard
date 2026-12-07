/** @type {import('tailwindcss').Config} */
export default {
  darkMode: "class",
  content: ["./index.html", "./src/**/*.{ts,tsx}"],
  theme: {
    extend: {
      colors: {
        paper: "#FCFBF8",
        slate: {
          50: "#F6F3EC",
          100: "#EEEAE0",
          200: "#E3DDD1",
          300: "#CFC7B8",
          400: "#8E877B",
          500: "#696359",
          600: "#4A463F",
          700: "#33302B",
          800: "#24221F",
          900: "#191816",
          950: "#11100F",
        },
      },
      fontFamily: {
        sans: [
          "Inter",
          "-apple-system",
          "BlinkMacSystemFont",
          "PingFang SC",
          "Microsoft YaHei",
          "Segoe UI",
          "sans-serif",
        ],
        mono: [
          "JetBrains Mono",
          "Fira Code",
          "SFMono-Regular",
          "Menlo",
          "Monaco",
          "Consolas",
          "monospace",
        ],
      },
    },
  },
  plugins: [],
};

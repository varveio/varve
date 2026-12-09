
/** VarveLogo renders the local outlined lockup, or the chevron mark alone, with scheme-aware strokes. Its height is the style's, 20 px unless a bar says otherwise, and its width follows. */
export function VarveLogo({ markOnly = false }: { markOnly?: boolean }) {
  return <svg
    xmlns="http://www.w3.org/2000/svg"
    viewBox={markOnly ? "0 16 64 40" : "0 16 196 40"}
    aria-hidden="true"
    focusable="false"
    className="varve-logo"
  >
    <g transform="translate(0,4)" fill="none" strokeLinecap="round" strokeLinejoin="round" strokeWidth="3.4">
      <path className="mark-start" d="M8 15 L32 28 L56 15" />
      <path className="mark-middle" d="M13 24 L32 35 L51 24" />
      <path className="mark-end" d="M18 33 L32 42 L46 33" />
      <path className="mark-base" d="M23 42 L32 49 L41 42" />
    </g>
    {!markOnly && <path transform="translate(72,51)" fill="currentColor" d="M9.54 0 0.38 -29.67V-29.9H6.4L13.96 -5.06H14.88L22.37 -29.9H28.08V-29.67L18.93 0Z M38.67 0.49Q35.52 0.49 33.45 -1.05Q31.38 -2.59 30.36 -5.3Q29.34 -8.02 29.34 -11.53Q29.34 -15.12 30.37 -17.81Q31.41 -20.5 33.48 -21.99Q35.56 -23.49 38.66 -23.49Q41.13 -23.49 42.68 -22.51Q44.23 -21.53 44.99 -20.01H45.91V-23H51.14V0H45.91V-2.99H44.99Q44.23 -1.55 42.69 -0.53Q41.15 0.49 38.67 0.49ZM40.06 -3.65Q42.53 -3.65 44.01 -5.78Q45.48 -7.92 45.48 -11.5Q45.48 -15.11 44.01 -17.23Q42.53 -19.35 40.06 -19.35Q37.78 -19.35 36.5 -17.36Q35.22 -15.37 35.22 -11.5Q35.22 -7.63 36.5 -5.64Q37.78 -3.65 40.06 -3.65Z M56.47 0V-23H61.65V-18.86H62.57Q62.8 -19.96 63.42 -20.96Q64.03 -21.96 65.33 -22.6Q66.62 -23.23 68.84 -23.23H69.95V-18.05H68.39Q65.09 -18.05 63.63 -16.37Q62.17 -14.69 62.17 -11.27V0Z M77.8 0 71.08 -22.77V-23H76.83L81.99 -4.66H82.91L88.09 -23H93.33V-22.77L86.62 0Z M105.67 0.57Q100.32 0.57 97.53 -2.7Q94.73 -5.97 94.73 -11.53Q94.73 -15.25 95.98 -17.94Q97.24 -20.62 99.66 -22.1Q102.09 -23.57 105.6 -23.57Q110.64 -23.57 113.31 -20.48Q115.98 -17.38 115.98 -11.41V-10.14H100.28Q100.47 -7.11 101.85 -5.32Q103.23 -3.53 105.68 -3.53Q107.58 -3.53 108.73 -4.64Q109.89 -5.75 110.29 -7.36H115.7Q115.31 -5.19 114.13 -3.4Q112.95 -1.6 110.87 -0.51Q108.78 0.57 105.67 0.57ZM100.29 -13.82H110.43Q110.29 -16.61 109.05 -18.13Q107.82 -19.65 105.57 -19.65Q103.3 -19.65 101.95 -18.17Q100.6 -16.7 100.29 -13.82Z" />}
  </svg>;
}

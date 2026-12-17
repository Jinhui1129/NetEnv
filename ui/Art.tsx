// Pure vector illustration. No resources leave the loopback origin.
export function NetworkArt() {
  return (
    <svg className="network-art" viewBox="0 0 450 260" fill="none" aria-hidden="true">
      <defs>
        <linearGradient id="panel" x2="1" y2="1">
          <stop stopColor="#fff" />
          <stop offset="1" stopColor="#ddf4e7" />
        </linearGradient>
        <linearGradient id="dark" x2="1" y2="1">
          <stop stopColor="#357f70" />
          <stop offset="1" stopColor="#0e433d" />
        </linearGradient>
        <linearGradient id="green" x2=".9" y2=".8">
          <stop stopColor="#cef7bf" />
          <stop offset="1" stopColor="#6dcaa6" />
        </linearGradient>
        <pattern id="grid" width="56" height="30" patternUnits="userSpaceOnUse">
          <path d="M0 0 56 30M56 0 0 30" stroke="#6f9a8b" strokeWidth=".65" opacity=".35" />
        </pattern>
        <radialGradient id="fade">
          <stop stopColor="white" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
        <mask id="cut">
          <ellipse cx="222" cy="150" rx="233" ry="120" fill="url(#fade)" />
        </mask>
        <g id="node" stroke="#296859" strokeWidth="1.4" strokeLinejoin="round">
          <path
            d="M0 3 41 25 0 47-41 25Z"
            fill="#276452"
            stroke="none"
            opacity=".11"
            transform="translate(0 5)"
          />
          <path d="M-36 3v15q0 3 4 5l28 15q4 2 8 0l28-15q4-2 4-5V3Z" fill="url(#dark)" />
          <path d="M-33 0-4-15q4-2 8 0L33 0q6 3 0 6L4 21q-4 2-8 0L-33 6q-6-3 0-6Z" fill="url(#panel)" />
          <path d="m-27 15 10 5" stroke="#b6f9ad" strokeWidth="2.6" strokeLinecap="round" />
          <path d="m26 16-1 1m-4 2-1 1" stroke="#d7f6e4" strokeWidth="2.4" strokeLinecap="round" />
        </g>
      </defs>
      <path d="M0 0H450V260H0Z" fill="url(#grid)" mask="url(#cut)" />
      <g strokeLinecap="round" strokeLinejoin="round">
        <path
          d="m62 138 101-54q5-3 11 0l200 107m-141 27 130-70-62-33M95 154l-40 22 91 48 55-30"
          stroke="#649a8d"
          strokeWidth="1.6"
          strokeDasharray="4 5"
        />
        <path d="m78 139 142 76q5 3 11 0l139-74" stroke="#20856b" strokeWidth="2" />
        <circle cx="95" cy="148" r="4" fill="#9ce9ac" stroke="#226958" strokeWidth="1.6" />
        <circle cx="331" cy="162" r="4" fill="#9ce9ac" stroke="#226958" strokeWidth="1.6" />
        <use href="#node" x="70" y="112" />
        <use href="#node" x="70" y="92" />
        <use href="#node" x="377" y="115" />
        <use href="#node" x="377" y="95" />
        <path d="m118 161 121-66 97 51-123 67Z" fill="#13493c" opacity=".12" transform="translate(0 8)" />
        <path
          d="M120 152v10q0 4 5 7l82 44q6 3 12 0l107-57q5-3 5-7v-11"
          stroke="#246656"
          strokeWidth="1.6"
          fill="url(#green)"
        />
        <path
          d="m124 147 108-58q6-3 12 0l82 43q10 6 0 11l-107 58q-6 3-12 0l-83-44q-9-5 0-10Z"
          fill="url(#panel)"
          stroke="#246656"
          strokeWidth="1.6"
        />
        <path d="m154 157 94-51 49 27-94 50Z" fill="#4f9e7e" opacity=".21" />
        <g transform="matrix(1 -.53 0 1 148 79)">
          <rect
            x="7"
            y="4"
            width="137"
            height="98"
            rx="9"
            fill="#6cc49d"
            stroke="#175f50"
            strokeWidth="1.8"
          />
          <rect width="137" height="98" rx="9" fill="url(#dark)" stroke="#175f50" strokeWidth="2" />
          <path d="M4 20h129v68a6 6 0 0 1-6 6H10a6 6 0 0 1-6-6Z" fill="url(#panel)" />
          <circle cx="12" cy="11" r="2.5" fill="#bbf3ae" />
          <circle cx="21" cy="11" r="2.5" fill="#f9df94" />
          <circle cx="30" cy="11" r="2.5" fill="#f3f8eb" />
          <path d="M46 11h77" stroke="#6d9f90" strokeWidth="4" />
          <g stroke="#34806a" strokeWidth="1.8">
            <circle cx="68" cy="56" r="26" fill="url(#green)" />
            <ellipse cx="68" cy="56" rx="12" ry="26" />
            <path d="M42 56h52M46 43q22 8 44 0M46 69q22-8 44 0" />
          </g>
        </g>
        <path d="m236 177 29-16" stroke="#508876" strokeWidth="3" />
        <g transform="translate(278 111)">
          <path
            d="M0 1q14 9 29 5l5 5v26q0 30-26 48L0 81Q-27 68-27 41V20Q-12 17 0 1Z"
            fill="#155e4d"
            stroke="#16594b"
            strokeWidth="2"
          />
          <path
            d="M6 5q15 10 28 6v26q0 29-26 48Q-21 72-21 45V24Q-6 20 6 5Z"
            fill="url(#green)"
            stroke="#16594b"
            strokeWidth="2"
          />
          <path d="m-6 45 10 9 16-23" stroke="#174f44" strokeWidth="5.5" />
        </g>
        <path
          d="M107 31v20m-10-10h20M350 50v15m-7.5-7.5h15M147 209v14m-7-7h14"
          stroke="#51aa83"
          strokeWidth="2"
        />
        <circle cx="321" cy="21" r="4" fill="#ffc872" />
        <circle cx="40" cy="189" r="3" fill="#65b897" />
      </g>
    </svg>
  )
}

export function Lines() {
  return (
    <svg viewBox="0 0 224 150" className="lines" fill="none" aria-hidden="true">
      {Array.from({ length: 12 }, (_, i) => (
        <path
          key={i}
          d={`M-10 ${65 + i * 8}C60 ${-10 + i * 10} 115 ${169 - i * 2} 240 ${30 - i * 5}`}
          stroke="#94e2b6"
          opacity={0.11 + i * 0.011}
        />
      ))}
    </svg>
  )
}

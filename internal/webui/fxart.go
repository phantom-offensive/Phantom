package webui

// fxArtSVG is the fixed background artwork layer shared by the dashboard and
// auth pages. Inline styles are scoped under #fx-art and inherit theme colors
// via the dashboard (--violet/--cyan) and auth (--acc/--acc2) variables.
const fxArtSVG = `<svg id="fx-art-svg" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMid slice" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
<style>
#fx-art{position:fixed;inset:0;z-index:-1;pointer-events:none;overflow:hidden;display:flex;align-items:center;justify-content:center}
#fx-art-svg{width:100%;height:100%;opacity:.62}
#fx-art .a1{fill:var(--violet,var(--acc,#00ff88))}
#fx-art .a2{fill:var(--cyan,var(--acc2,#22d3ee))}
#fx-art .d1{fill:var(--violet,var(--acc,#00ff88));opacity:.4}
#fx-art .d2{fill:var(--cyan,var(--acc2,#22d3ee));opacity:.35}
#fx-art .s1{fill:none;stroke:var(--violet,var(--acc,#00ff88))}
#fx-art .s2{fill:none;stroke:var(--cyan,var(--acc2,#22d3ee))}
#fx-art .mono{font-family:'JetBrains Mono',Consolas,ui-monospace,monospace}
#fx-art .flow{stroke-dasharray:8 16;animation:fxArtFlow 2.8s linear infinite}
@keyframes fxArtFlow{to{stroke-dashoffset:-96}}
#fx-art .pulse{animation:fxArtPulse 4.2s ease-in-out infinite}
@keyframes fxArtPulse{0%,100%{opacity:.55}50%{opacity:1}}
#fx-art .blink{animation:fxArtBlink 2.2s steps(1) infinite}
@keyframes fxArtBlink{0%,60%{opacity:1}61%,100%{opacity:.15}}
#fx-art .flicker{animation:fxArtFlicker 7s linear infinite}
@keyframes fxArtFlicker{0%,92%,100%{opacity:1}93%{opacity:.45}95%{opacity:.85}97%{opacity:.55}}
#fx-art .scan{animation:fxArtScan 4.5s linear infinite}
@keyframes fxArtScan{0%{transform:translateY(-30px);opacity:0}12%{opacity:.65}88%{opacity:.65}100%{transform:translateY(210px);opacity:0}}
[data-theme="light"] #fx-art{display:none}
@media(prefers-reduced-motion:reduce){#fx-art .flow,#fx-art .pulse,#fx-art .blink,#fx-art .flicker,#fx-art .scan{animation:none!important}}
</style>
<defs>
<linearGradient id="fxHood" x1="0" y1="0" x2="0" y2="1">
<stop offset="0" style="stop-color:#0b1a12;stop-opacity:.92"/>
<stop offset="1" style="stop-color:#020805;stop-opacity:.15"/>
</linearGradient>
<radialGradient id="fxHalo" cx="50%" cy="50%" r="50%">
<stop offset="0" style="stop-color:var(--violet,var(--acc,#00ff88));stop-opacity:.22"/>
<stop offset=".6" style="stop-color:var(--cyan,var(--acc2,#22d3ee));stop-opacity:.07"/>
<stop offset="1" style="stop-color:#000000;stop-opacity:0"/>
</radialGradient>
<filter id="fxGlowSm" x="-50%" y="-50%" width="200%" height="200%">
<feGaussianBlur stdDeviation="3" result="b"/>
<feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge>
</filter>
</defs>

<!-- ambient halo -->
<ellipse cx="720" cy="430" rx="430" ry="360" fill="url(#fxHalo)"/>

<!-- HUD reticle rings -->
<g opacity=".35">
<circle class="s2" cx="720" cy="350" r="168" stroke-width="1.2" stroke-dasharray="3 9"/>
<circle class="s1" cx="720" cy="350" r="205" stroke-width="1" stroke-dasharray="42 16"/>
<path class="s2" stroke-width="1.4" d="M720 130 V172 M720 528 V570 M500 350 H542 M898 350 H940"/>
<circle class="a2" cx="720" cy="350" r="6"/>
<path class="s1" stroke-width="1" d="M552 190 L570 208 M888 190 L870 208 M552 510 L570 492 M888 510 L870 492"/>
</g>

<!-- circuit traces -->
<g opacity=".55">
<path class="s1 flow" stroke-width="1.6" d="M0 180 H120 L170 230 H330"/>
<path class="s2 flow" stroke-width="1.4" d="M0 660 H90 L140 610 H300"/>
<path class="s1" stroke-width="1.4" d="M1440 240 H1330 L1280 290 H1140"/>
<path class="s2 flow" stroke-width="1.5" d="M1440 700 H1350 L1300 650 H1110"/>
<path class="s1" stroke-width="1.2" d="M170 230 V330 M300 610 V560"/>
<path class="s2" stroke-width="1.2" d="M1280 290 V380 M1110 650 V580"/>
<path class="s1 flow" stroke-width="1.4" d="M430 470 L520 470 L560 510 H620"/>
<path class="s2 flow" stroke-width="1.4" d="M1010 470 L920 470 L880 510 H820"/>
<circle class="a1" cx="330" cy="230" r="4"/><circle class="a2" cx="140" cy="610" r="4"/>
<circle class="a1" cx="1140" cy="290" r="4"/><circle class="a2" cx="1300" cy="650" r="4"/>
<circle class="a2" cx="170" cy="330" r="3"/><circle class="a1" cx="300" cy="560" r="3"/>
<circle class="a1" cx="1280" cy="380" r="3"/><circle class="a2" cx="1110" cy="580" r="3"/>
</g>

<!-- binary streams -->
<g class="mono" font-size="13" letter-spacing="3">
<text class="d2" x="46" y="120">01001000 01000001 01000011 01001011</text>
<text class="d1" x="46" y="148">01000101 01010010 00100000 01001101</text>
<text class="d2" x="46" y="176">01001001 01001110 01000100 00111100</text>
<text class="d1" x="330" y="96">01110011 01111001 01110011 01110100</text>
<text class="d2" x="1050" y="112">01110011 01101000 01100101 01101100</text>
<text class="d1" x="1050" y="140">01101100 00111010 00101111 01100010</text>
<text class="d2" x="1120" y="720">01010010 01001111 01001111 01010100</text>
<text class="d1" x="1120" y="748">01000001 01000011 01000011 01000101</text>
<text class="d2" x="90" y="770">01010011 01000101 01000011 01010101</text>
<text class="d1" x="90" y="798">01010010 01000101 00100000 01010011</text>
</g>

<!-- left terminal -->
<g class="flicker">
<rect x="86" y="238" width="360" height="252" rx="14" fill="rgba(2,8,5,0.55)" stroke="var(--violet,var(--acc,#00ff88))" stroke-opacity=".55" stroke-width="1.4"/>
<path class="s1" stroke-width="1" stroke-opacity=".45" d="M86 276 H446"/>
<circle cx="108" cy="257" r="5" class="a1" opacity=".8"/>
<circle cx="126" cy="257" r="5" class="a2" opacity=".7"/>
<circle cx="144" cy="257" r="5" class="a1" opacity=".45"/>
<text class="mono d1" x="164" y="262" font-size="12">root@phantom: ~/ops</text>
<g class="mono" font-size="13.5">
<text class="a1" x="108" y="306" opacity=".85">$ nmap -sV -T4 10.10.0.0/24</text>
<text class="d1" x="108" y="330">22/tcp  open  ssh</text>
<text class="d1" x="108" y="352">80/tcp  open  http</text>
<text class="d1" x="108" y="374">443/tcp open  ssl/https</text>
<text class="a2" x="108" y="398" opacity=".85">$ ssh operator@10.10.14.7</text>
<text class="a1" x="108" y="422" opacity=".85">[+] session established</text>
<text class="a1" x="108" y="446" opacity=".9">root@target:~# <tspan class="blink">_</tspan></text>
</g>
<rect class="scan a2" x="90" y="286" width="352" height="2" opacity=".35"/>
</g>

<!-- right terminal -->
<g class="flicker">
<rect x="1002" y="196" width="356" height="264" rx="14" fill="rgba(2,8,5,0.55)" stroke="var(--cyan,var(--acc2,#22d3ee))" stroke-opacity=".5" stroke-width="1.4"/>
<path class="s2" stroke-width="1" stroke-opacity=".4" d="M1002 234 H1358"/>
<circle cx="1024" cy="215" r="5" class="a2" opacity=".75"/>
<circle cx="1042" cy="215" r="5" class="a1" opacity=".7"/>
<circle cx="1060" cy="215" r="5" class="a2" opacity=".4"/>
<text class="mono d2" x="1080" y="220" font-size="12">payload.log — live</text>
<g class="mono" font-size="13">
<text class="d2" x="1022" y="264">[+] agent 7f3a-c21d online</text>
<text class="d1" x="1022" y="288">[*] beacon 10s ±20% jitter</text>
<text class="d2" x="1022" y="312">[+] channel aes-256-gcm</text>
<text class="a1" x="1022" y="336" opacity=".85">[+] task: shell whoami</text>
<text class="a2" x="1022" y="360" opacity=".85">target\operator</text>
<text class="d1" x="1022" y="384">[+] exfil route: encrypted</text>
<text class="a1" x="1022" y="408" opacity=".8">[+] staging key loaded</text>
<text class="d2" x="1022" y="432">[+] root shell <tspan class="blink">▮</tspan></text>
</g>
<g opacity=".65">
<rect class="a1" x="1022" y="446" width="72" height="4" rx="2" opacity=".8"/>
<rect class="a2" x="1100" y="446" width="112" height="4" rx="2" opacity=".65"/>
<rect class="a1" x="1218" y="446" width="42" height="4" rx="2" opacity=".5"/>
</g>
<rect class="scan a2" x="1006" y="244" width="348" height="2" opacity=".3"/>
</g>

<!-- hooded operator -->
<g>
<path d="M720 150 C 640 150 590 220 585 315 C 582 380 600 420 630 450 C 610 480 540 520 500 600 C 470 660 455 760 450 900 L 990 900 C 985 760 970 660 940 600 C 900 520 830 480 810 450 C 840 420 858 380 855 315 C 850 220 800 150 720 150 Z" fill="url(#fxHood)" stroke="var(--violet,var(--acc,#00ff88))" stroke-width="2" stroke-opacity=".6"/>
<path class="s2" stroke-width="1.4" stroke-opacity=".5" d="M616 640 C 640 560 660 520 690 495 M824 640 C 800 560 780 520 750 495"/>
<path class="s1" stroke-width="1.2" stroke-opacity=".45" d="M720 640 V 880 M652 700 L788 700 M640 780 L800 780"/>
<path class="s1" stroke-width="1.5" stroke-opacity=".55" d="M720 175 C 660 175 615 235 610 315 C 607 370 622 405 650 432"/>
<path class="s1" stroke-width="1.5" stroke-opacity=".55" d="M720 175 C 780 175 825 235 830 315 C 833 370 818 405 790 432"/>
<path d="M720 246 C 674 246 648 290 648 344 C 648 398 676 436 720 458 C 764 436 792 398 792 344 C 792 290 766 246 720 246 Z" fill="rgba(0,0,0,0.72)" stroke="var(--cyan,var(--acc2,#22d3ee))" stroke-width="1.2" stroke-opacity=".45"/>
<g filter="url(#fxGlowSm)">
<path class="a2 pulse" d="M666 338 L706 350 L696 368 L660 358 Z"/>
<path class="a2 pulse" d="M774 338 L734 350 L744 368 L780 358 Z"/>
</g>
<path class="s2" stroke-width="1.1" stroke-opacity=".4" d="M700 400 H740 M706 414 H734 M712 428 H728"/>
<g transform="translate(720 660)">
<circle class="s1" r="36" stroke-width="1.4" stroke-opacity=".55" stroke-dasharray="6 5"/>
<circle class="s2" r="26" stroke-width="1.2" stroke-opacity=".5"/>
<path class="s1" stroke-width="1.6" stroke-opacity=".85" d="M0 -16 L15 -9 L15 4 C 15 12 7 16 0 18 C -7 16 -15 12 -15 4 L -15 -9 Z"/>
<path class="a2" d="M-6 -2 H-1 V2 H-6 Z M1 -2 H6 V2 H1 Z"/>
<path class="s2" stroke-width="1.6" d="M-4 8 H4"/>
</g>
<g class="mono d1" font-size="11" opacity=".5">
<text x="516" y="640">01010011 01011001 01010011</text>
<text x="508" y="662">01010100 01000101 01001101</text>
<text x="820" y="640">01000101 01011000 01000101</text>
<text x="820" y="662">01000011 01010101 01010100</text>
</g>
</g>

<!-- padlock -->
<g opacity=".5" transform="translate(196 596)">
<rect class="s1" x="0" y="26" width="44" height="34" rx="7" stroke-width="1.6"/>
<path class="s2" d="M11 26 V16 C 11 5 33 5 33 16 V26" stroke-width="1.6"/>
<circle class="a2" cx="22" cy="42" r="4"/>
<path class="s2" stroke-width="1.4" d="M22 46 V54"/>
</g>

<!-- horizon -->
<path class="s1" stroke-width="1.2" stroke-opacity=".4" d="M0 892 H1440"/>
<text class="mono d2" x="520" y="880" font-size="12" letter-spacing="4" opacity=".7">// PHANTOM C2 // AUTHORIZED OPERATIONS ONLY //</text>
</svg>`

// The places the Wi-Fi rules database knows about.
const CODES = 'AD AE AF AI AL AM AN AR AS AT AU AW AZ BA BB BD BE BF BG BH BL BM BN BO BR BS BT BW BY BZ CA CF CH CI CL CN CO CR CU CX CY CZ DE DK DM DO DZ EC EE EG ES ET FI FM FR GB GD GE GF GH GL GP GR GT GU GY HK HN HR HT HU ID IE IL IN IR IS IT JM JO JP KE KH KN KP KR KW KY KZ LB LC LI LK LS LT LU LV MA MC MD ME MF MH MK MN MO MP MQ MR MT MU MV MW MX MY NA NG NI NL NO NP NZ OM PA PE PF PG PH PK PL PM PR PT PW PY QA RE RO RS RU RW SA SE SG SI SK SN SR SV SX SY TC TD TG TH TN TR TT TW TZ UA UG US UY UZ VC VE VI VN VU WF WS YE YT ZA ZW'.split(' ');

/** Options for a country list. */
export function countries(current) {
  let name = (c) => c;
  try { const n = new Intl.DisplayNames([navigator.language || 'en'], { type: 'region' }); name = (c) => n.of(c) || c; } catch { /* old browser: show the codes */ }
  const all = CODES.map((c) => [c, name(c)]).sort((a, b) => a[1].localeCompare(b[1]));
  if (!CODES.includes(current)) all.unshift(['', 'Pick your country']);
  return all;
}

/** Best guess from the browser's own settings. */
export function guessCountry() {
  const zone = { London: 'GB', Paris: 'FR', Berlin: 'DE', Madrid: 'ES', Rome: 'IT', Amsterdam: 'NL', Brussels: 'BE', Zurich: 'CH', Vienna: 'AT', Dublin: 'IE', Lisbon: 'PT', Stockholm: 'SE', Oslo: 'NO', Copenhagen: 'DK', Helsinki: 'FI', Warsaw: 'PL', Prague: 'CZ', Athens: 'GR', New_York: 'US', Chicago: 'US', Denver: 'US', Los_Angeles: 'US', Phoenix: 'US', Anchorage: 'US', Honolulu: 'US', Detroit: 'US', Toronto: 'CA', Vancouver: 'CA', Edmonton: 'CA', Winnipeg: 'CA', Halifax: 'CA', Mexico_City: 'MX', Sao_Paulo: 'BR', Tokyo: 'JP', Seoul: 'KR', Shanghai: 'CN', Hong_Kong: 'HK', Taipei: 'TW', Singapore: 'SG', Kolkata: 'IN', Calcutta: 'IN', Sydney: 'AU', Melbourne: 'AU', Brisbane: 'AU', Perth: 'AU', Adelaide: 'AU', Auckland: 'NZ', Johannesburg: 'ZA' };
  try {
    const z = zone[Intl.DateTimeFormat().resolvedOptions().timeZone.split('/').pop()];
    if (z) return z;
  } catch { /* fall through */ }
  const m = /-([A-Z]{2})\b/.exec(navigator.language || '');
  return m && CODES.includes(m[1]) ? m[1] : '';
}

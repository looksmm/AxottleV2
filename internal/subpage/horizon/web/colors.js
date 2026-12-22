const guideColors = {
  blue:'#2568de',cyan:'#087b98',dark:'#243249',grape:'#9535b8',gray:'#5b687c',
  green:'#157647',indigo:'#4954c6',lime:'#527617',orange:'#b5500d',pink:'#bc286a',
  red:'#c0353d',teal:'#097769',violet:'#6742c9',yellow:'#97620d',
};
function guideColor(value) {
  if (typeof value !== 'string') return '';
  return /^#[a-f0-9]{6}$/i.test(value) ? value : Object.hasOwn(guideColors,value) ? guideColors[value] : '';
}

package selfsteal

import (
	_ "embed"
	"strings"
)

//go:embed tools.html
var utility string

type tool struct{ brand, accent, tagline, intro, guide, code string }

var tools = map[string]tool{
	"huelab": {"HueLab", "#5541c8", "Find your palette.", "Explore five coordinated colours. Select a swatch to keep it while you generate the next set.", "Select Generate to try a new palette. Click a swatch to lock or unlock it. Download the palette as CSS custom properties.", `
const grid=document.createElement('div');grid.id='colors';board.append(grid);
const locked=new Set(), colors=['#212752','#5C4DCF','#A596FB','#FBD67C','#FDA070'];
function paint(){
 grid.replaceChildren();
 colors.forEach((value,i)=>{
 const b=document.createElement('button');b.className='swatch';b.style.background=value;
 const rgb=value.match(/[0-9a-f]{2}/gi).map(c=>parseInt(c,16));
 b.style.color=rgb[0]*.299+rgb[1]*.587+rgb[2]*.114>152?'#14182c':'white';
 b.setAttribute('aria-pressed',locked.has(i));b.append(locked.has(i)?'Locked':'0'+(i+1));
 const text=document.createElement('strong');text.textContent=value;b.append(text);
 b.onclick=()=>{if(locked.has(i))locked.delete(i);else locked.add(i);paint();grid.children[i].focus()};
 grid.append(b)
 });
 out.textContent=locked.size+' of 5 locked';
}
button('Generate',()=>{const angle=Math.random()*360;colors.forEach((c,i)=>{
 if(locked.has(i))return;
 const k=angle+[-26,0,20,150,180][i],l=[.24,.44,.69,.78,.62][i];
 colors[i]='#'+[0,8,4].map(n=>{const x=(n+k/30+12)%12;return Math.round(255*(l-.76*Math.min(l,1-l)*Math.max(-1,Math.min(x-3,9-x,1)))).toString(16).padStart(2,'0')}).join('').toUpperCase();
});paint()});
button('Unlock all',()=>{locked.clear();paint()});
button('Download CSS',()=>download(':root {\n'+colors.map((c,i)=>'  --tone-'+(i+1)+': '+c+';').join('\n')+'\n}\n','palette.css'));paint();
`},
	"textbench": {"TextBench", "#126654", "A tidy place for text.", "Count words, clean up spacing and adjust letter case while you write.", "Paste or type plain text. Use Clean spacing to remove extra spaces and blank lines. Undo restores the previous transformation. Reading time assumes 200 words per minute.", `
const input=document.createElement('textarea');input.setAttribute('aria-label','Text');input.placeholder='Type or paste your text here…';board.append(input);
const history=[];
function update(){const s=input.value,words=(s.match(/\S+/gu)||[]).length;out.textContent=words+' words · '+Array.from(s).length+' characters · '+(s?s.split('\n').length:0)+' lines · '+Math.ceil(words/200)+' min read'}
input.oninput=update;
for(const [title,fn] of [['Clean spacing',s=>s.trim().replace(/[ \t]+/g,' ').replace(/ *\n */g,'\n').replace(/\n{3,}/g,'\n\n')],['Uppercase',s=>s.toUpperCase()],['Lowercase',s=>s.toLowerCase()]]){
 button(title,()=>{history.push(input.value);if(history.length>12)history.shift();input.value=fn(input.value);update()})
}
button('Undo',()=>{if(history.length)input.value=history.pop();update()});
button('Download TXT',()=>download(input.value,'draft.txt'));update();
`},
	"jsonsmith": {"JSONSmith", "#1052a8", "JSON, made readable.", "Check your document, format it for review or compact it for transfer.", "Type a JSON document and choose Validate. Format and Compact preserve the original numeric literals and key order. Syntax errors appear below the editor.", `
const input=document.createElement('textarea');input.spellcheck=false;input.setAttribute('aria-label','JSON');input.value='{"garden":{"herbs":["basil","mint"],"pots":4,"sunny":true}}';board.append(input);
function valid(){try{JSON.parse(input.value);out.textContent='Valid JSON · '+new Blob([input.value]).size+' bytes';return true}catch(e){out.textContent=e.message;return false}}
function format(pretty){
 if(!valid())return;
 let level=0,quoted=false,escaped=false,s='',last='';
 const line=()=>pretty?'\n'+'  '.repeat(level):'';
 for(const c of input.value){
  if(quoted){s+=c;if(!escaped&&c==='"')quoted=false;escaped=!escaped&&c==='\\';continue}
  if(/\s/.test(c))continue;
  if(']}'.includes(c)){level--;if(!'[{'.includes(last))s+=line()}
  else if('[{,'.includes(last)&&last)s+=line();
  if('[{'.includes(c)){level++;if(level>150){out.textContent='Nesting exceeds 150 levels';return}}
  if(c==='"')quoted=true;
  s+=c===':'&&pretty?': ':c;last=c;
  if(s.length>4000000){out.textContent='Result exceeds 4 million characters';return}
 }
 input.value=s;valid();
}
input.oninput=()=>out.textContent='';
button('Format',()=>format(true));button('Compact',()=>format(false));button('Validate',valid);
button('Download JSON',()=>{if(valid())download(input.value,'document.json')});format(true);
`},
}

func utilitySite(slug string) map[string]string {
	t, ok := tools[slug]
	if !ok {
		return nil
	}
	index := strings.NewReplacer("@brand@", t.brand, "@accent@", t.accent, "@tagline@", t.tagline, "@intro@", t.intro, "@guide@", t.guide, "@code@", t.code).Replace(utility)
	return map[string]string{"index.html": index, "robots.txt": "User-agent: *\nDisallow: /\n"}
}

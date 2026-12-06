import {messages} from './i18n';

export function normalizeTagInput(raw:string):string {
 return raw.trim().replace(/^#+/,'').trim();
}

export function createTagEditor(options:{
 dialog:HTMLDialogElement;
 form:HTMLFormElement;
 chips:HTMLElement;
 input:HTMLInputElement;
 suggestions:HTMLElement;
 suggestWrap:HTMLElement;
 error:HTMLElement;
 close:()=>void;
 onSave:(tags:string[])=>Promise<void>;
}){
 let currentTags:string[]=[];
 let knownTags:string[]=[];
 let saving=false;
 const addTag=(raw:string)=>{
  const tag=normalizeTagInput(raw);
  if(!tag)return false;
  if(!currentTags.includes(tag)){
   if(currentTags.length>=32||Array.from(tag).length>80){
    options.error.textContent=messages.bCaptureInvalidTags();
    options.error.hidden=false;
    return false;
   }
   currentTags=[...currentTags,tag];
   options.error.hidden=true;
   render();
  }
  return true;
 };
 const removeTag=(tag:string)=>{
  currentTags=currentTags.filter(t=>t!==tag);
  options.error.hidden=true;
  render();
 };
 const render=()=>{
  options.chips.replaceChildren();
  if(!currentTags.length){
   const empty=document.createElement('span');
   empty.className='tag-empty-note';
   empty.textContent=messages.fNoTagsYet();
   options.chips.append(empty);
  }else{
   for(const tag of currentTags){
    const chip=document.createElement('span');
    chip.className='tag-chip';
    const label=document.createElement('span');
    label.textContent='#'+tag;
    const remove=document.createElement('button');
    remove.type='button';
    remove.className='tag-chip-remove';
    remove.textContent='×';
    remove.setAttribute('aria-label',messages.fRemoveTag(tag));
    remove.onclick=()=>removeTag(tag);
    chip.append(label,remove);
    options.chips.append(chip);
   }
  }
  const available=knownTags.filter(t=>!currentTags.includes(t));
  options.suggestWrap.hidden=available.length===0;
  options.suggestions.replaceChildren();
  for(const tag of available){
   const button=document.createElement('button');
   button.type='button';
   button.className='tag-suggest-chip';
   button.textContent='+ #'+tag;
   button.onclick=()=>{addTag(tag);options.input.focus()};
   options.suggestions.append(button);
  }
 };
 options.input.addEventListener('keydown',e=>{
  if(e.isComposing)return;
  if(e.key==='Enter'||e.key===','){
   if(options.input.value.trim()){
    e.preventDefault();
    if(addTag(options.input.value))options.input.value='';
   }else if(e.key===','){
    e.preventDefault();
   }
  }else if(e.key==='Backspace'&&!options.input.value&&currentTags.length){
   currentTags=currentTags.slice(0,-1);
   options.error.hidden=true;
   render();
  }
 });
 options.form.addEventListener('submit',e=>{
  e.preventDefault();
  if(saving)return;
  if(options.input.value.trim()){
   if(!addTag(options.input.value))return;
   options.input.value='';
  }
  saving=true;
  options.error.hidden=true;
  void options.onSave([...currentTags]).then(()=>{
   options.close();
  },err=>{
   options.error.textContent=err instanceof Error?err.message:String(err);
   options.error.hidden=false;
  }).finally(()=>{saving=false});
 });
 return {
  open(tags:string[],workspaceTags:string[]){
   currentTags=[...tags];
   knownTags=[...workspaceTags];
   options.input.value='';
   options.error.hidden=true;
   render();
  },
  localize(){
   if(options.dialog.open)render();
  },
 };
}

import type {EditorView} from '@codemirror/view';

export function createTypewriterScroll(scroll:HTMLElement,active:()=>boolean){
 let pointerDown=false;
 scroll.addEventListener('pointerdown',()=>{pointerDown=true},{passive:true});
 const release=()=>{pointerDown=false};
 window.addEventListener('pointerup',release,{passive:true});
 window.addEventListener('pointercancel',release,{passive:true});
 return {
  schedule(view:EditorView){
   if(!active()||pointerDown||!view.hasFocus)return;
   const head=view.state.selection.main.head;
   view.requestMeasure({
    key:this,
    read:()=>({coords:view.coordsAtPos(head),rect:scroll.getBoundingClientRect()}),
    write:({coords,rect})=>{
     if(!coords||!active()||pointerDown)return;
     const target=rect.top+rect.height*0.45;
     const delta=coords.top-target;
     if(Math.abs(delta)>20)scroll.scrollTop=Math.max(0,scroll.scrollTop+delta);
    },
   });
  },
 };
}

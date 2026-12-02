package main

import (
	"os/exec"
	"testing"
)

func TestSSHAuthorizationUIUsesTextAndRetainsBusyState(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node required for real UI regression", err)
	}
	script := `const assert=require('assert');const elements=new Map();
 global.document={getElementById:id=>{if(!elements.has(id))elements.set(id,{textContent:'',disabled:false,replaceChildren(){},append(){}});return elements.get(id)}};
 global.setInterval=()=>{};global.fetch=async()=>({ok:true,json:async()=>({})});
 ` + appJS + `
 (async()=>{await new Promise(r=>setTimeout(r,0));
 api=async path=>({active:{id:'example',state:'cancelling',input_count:966},transport:{state:'waiting_ssh_authorization',last_check_url:'https://login.tailscale.com/a/test123',check_url_current:false},native_conflicts:[],history:[]});
 detail=async()=>{};await poll();
 assert($('active').textContent.includes('等待 SSH 授权'),$('active').textContent);
 assert($('active').textContent.includes('可能已过期'),$('active').textContent);
 assert($('active').textContent.includes('https://login.tailscale.com/a/test123'));
 assert.strictEqual($('start').disabled,true);
 })().catch(e=>{console.error(e);process.exitCode=1});`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("UI regression: %v\n%s", err, out)
	}
}

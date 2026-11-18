
/* ---------------- Interactive implementation layer ---------------- */
const pages=[...document.querySelectorAll('.page')];
const nav=[...document.querySelectorAll('.nav button[data-page]')];
const store={
seq:{client:0,portfolio:0,ips:0,opp:0,property:0,sukuk:0,fd:0,mansa:0,financing:0,order:0,txn:0,journal:0},
clients:[], portfolios:[], ips:[], opportunities:[], properties:[], leases:[], propertyDocuments:[], propertyInvoices:[], propertyExpenses:[], propertyValuations:[], sukuk:[], fixedDeposits:[], mansa:[], financings:[], financingRepayments:[], financingSecurities:[], financingDocuments:[], orders:[], transactions:[],
currencies:{KES:1,USD:129.5,GBP:174.2,EUR:151.3}
};
const initial={
clientFunds:0, receipts:0, investments:0, profit:0, fees:0, withdrawals:0
};
function go(id){pages.forEach(p=>p.classList.toggle('active',p.id===id));nav.forEach(n=>n.classList.toggle('active',n.dataset.page===id));window.scrollTo({top:0,behavior:'smooth'});}
nav.forEach(n=>n.addEventListener('click',()=>go(n.dataset.page)));
function toast(msg){const el=document.getElementById('toast');if(!el)return;el.textContent=msg;el.classList.add('show');clearTimeout(window._toast);window._toast=setTimeout(()=>el.classList.remove('show'),2600)}
function money(v,ccy='KES'){const n=Number(v)||0;return new Intl.NumberFormat('en-US',{maximumFractionDigits:2}).format(n)+(ccy==='KES'?'':' '+ccy)}
function today(){return new Date().toISOString().slice(0,10)}
function calcValuation(){
let gross=0;document.querySelectorAll('.valAsset').forEach(i=>gross+=Number(i.value)||0);
let liab=0;document.querySelectorAll('.valLiab').forEach(i=>liab+=Number(i.value)||0);
const nav=gross-liab;
const units=Number(document.getElementById('valUnits').value)||1;
document.getElementById('valGrossOut').textContent='KSh '+money(gross);
document.getElementById('valLiabOut').textContent='KSh '+money(liab);
document.getElementById('valNavOut').textContent='KSh '+money(nav);
document.getElementById('valNavUnitOut').textContent='KSh '+(nav/units).toFixed(2);
document.getElementById('valFormula').textContent='KSh '+money(gross)+' − KSh '+money(liab)+' = KSh '+money(nav);
document.querySelectorAll('.valAsset').forEach(i=>{
const td=i.closest('tr').querySelector('.valPct');
if(td)td.textContent=(gross?((Number(i.value)||0)/(gross*100)):0).toFixed(1)+'%';
});
}
function checkExceptions(){
const open=document.querySelectorAll('.valExc:not(:checked)').length;
const btn=document.getElementById('valRunBtn');
const status=document.getElementById('valExcStatus');
if(open>0){
btn.disabled=true;btn.textContent='Resolve '+open+' exception'+(open>1?'s':'')+' to finalize';
status.style.color='var(--amber)';
}else{
btn.disabled=false;btn.textContent='Run Valuation';status.style.color='var(--green)';
}
}
function runValuation(){
calcValuation();
const stamp=new Date().toLocaleString('en-GB',{day:'2-digit',month:'short',year:'numeric',hour:'2-digit',minute:'2-digit'}).replace(',',',');
appendRow('valLogTable',[stamp,document.getElementById('valGrossOut').textContent,document.getElementById('valLiabOut').textContent,document.getElementById('valNavOut').textContent,document.getElementById('valNavUnitOut').textContent,'<span class="pill pg">Finalized</span>','Treasury']);
toast('Valuation finalized — NAV '+document.getElementById('valNavOut').textContent+' published');
}
calcValuation();checkExceptions();
function calcFDProfit(){
const [y,m]=document.getElementById('fdPeriod').value.split('-').map(Number);
const monthStart=new Date(y,m-1,1),monthEnd=new Date(y,m-1,new Date(y,m,0).getDate());
let totalKES=0;
document.querySelectorAll('#fd tr[data-principal]').forEach(tr=>{
const p=Number(tr.dataset.principal),rate=Number(tr.dataset.rate),ccy=tr.dataset.ccy;
const start=new Date(tr.dataset.start),maturity=new Date(tr.dataset.maturity);
const s=start>monthStart?start:monthStart,e=maturity<monthEnd?maturity:monthEnd;
const days=Math.max(0,Math.round((e-s)/86400000)+1);
const profit=days>0?(p*rate/100*days/365):0;
tr.querySelector('.fdProfit').textContent=days>0?ccy+' '+money(profit):'— (not held this period)';
totalKES+=profit*(ccy==='KES'?1:(store.currencies[ccy]||1));
});
document.getElementById('fdMonthlyOut').textContent='KSh '+money(totalKES);
document.getElementById('fdPeriodLabel').textContent=monthStart.toLocaleString('en-GB',{month:'long',year:'numeric'})+' · Actual/365';
}
calcFDProfit();
function downloadBlob(blob,name){const a=document.createElement('a');a.href=URL.createObjectURL(blob);a.download=name;document.body.appendChild(a);a.click();a.remove();setTimeout(()=>URL.revokeObjectURL(a.href),1000)}
function exportTable(id,filename){const table=document.getElementById(id);if(!table){toast('No exportable table on this tab');return}let csv=[...table.rows].filter(r=>!r.classList.contains('empty-row')).map(r=>[...r.cells].map(c=>'"'+c.innerText.replaceAll('"','""')+'"').join(',')).join('\n');downloadBlob(new Blob([csv],{type:'text/csv;charset=utf-8'}),filename.replace(/.xlsx$/i,'.csv'));toast('Excel-compatible CSV exported')}
function printCurrent(title){const old=document.title;document.title='Salaam — '+title;window.print();setTimeout(()=>document.title=old,800)}
function exportStatementExcel(){exportTable('fundsLedger','client-funds-statement.csv')}
function exportReportExcel(){exportTable('fundsLedger','report-pack.csv')}
function exportAudit(){exportTable('auditTable','audit-trail.csv')}
function exportPpt(){const content='Salaam Investment Bank\nFund Management Report Pack\nGenerated: '+new Date().toLocaleString()+'\nClient Funds Statement\nClient Portfolio Statement\nInvestment Register\nProfitability\nClient Profit Allocation\nIncome / Profit\nAUM\nAnalytics\nAccounting Pack';downloadBlob(new Blob([content],{type:'application/vnd.ms-powerpoint'}),'salaam-report-pack.ppt');toast('PowerPoint-compatible report outline exported')}
function addAudit(action,ref){const body=document.querySelector('#auditTable tbody');if(body){const tr=document.createElement('tr');tr.innerHTML='<td>'+new Date().toLocaleTimeString('en-US',{hour:'2-digit',minute:'2-digit'})+'</td><td>User</td><td>System</td><td>'+action+'</td><td>'+ref+'</td><td>Interactive prototype</td>';body.prepend(tr)}}
function openTxn(type){openForm('transaction',{type:type||'Receipt'})}
function closeTxn(){document.getElementById('txnModal')?.classList.remove('show')}
function openReport(type){document.getElementById('reportModal')?.classList.add('show'); if(type) toast('Report preview refreshed for '+type)}
function closeReport(){document.getElementById('reportModal')?.classList.remove('show')}
/* Inner tabs: every tab changes state/content rather than behaving like a static button. */
const tabData={
property:{'Properties':['Property','Location','Acquisition','Current Value','Occupancy','Rent YTD','Next Valuation'], 'Tenants & Leases':['Tenant','Property','Lease Start','Lease End','Annual Rent','Frequency','Rent Account','Status'], 'Documents':['Property','Document Type','Document','Version','Uploaded','Expiry','Status'], 'Rent Collection':['Invoice','Period','Tenant','Property','Rent Billed','Collected','Outstanding','Status'], 'Expenses':['Date','Property','Category','Description','Amount','Approval','Status'], 'Valuations':['Property','Valuation Date','Valuer','Previous Value','Current Value','Variance','Next Valuation']},
financing:{'Facilities':['Facility','Client','Principal','Profit Rate','Start','Maturity','Status'], 'Repayment Schedule':['Facility','No.','Due Date','Principal','Profit','Total Due','Balance','Status'], 'Security':['Facility','Security Type','Description','Value','Haircut','Coverage','Expiry','Status'], 'Documents':['Facility','Document Type','Document','Version','Uploaded','Expiry','Status'], 'Collections':['Date','Facility','Client','Amount','Type','Status']},
risk:{'Risk Register':['Portfolio','Risk Type','Rule','Limit','Current','Headroom','Status'], 'RBA Statutory Limits':['RBA Asset Class','Statutory Maximum','Internal Limit','Status'], 'Internal Limits':['Portfolio','Risk Rule','Internal Limit','Current','Headroom','Status'], 'Breaches':['Date','Portfolio','Risk Type','Breach','Owner','Action','Status']},
shariah:{'Client Screening':['Client','Client Type','KYC','AML / Sanctions','Risk','Reviewer','Decision','Action'], 'KYC Approval Queue':['Client','Reference','Documents','Reviewer','Decision','Approved By','Date'], 'AML / Sanctions':['Client','Screen','Result','Date','Reviewer','Status'], 'Evidence':['Client','Evidence Type','Document','Uploaded','Expiry','Status'], 'Exceptions':['Client','Issue','Severity','Owner','Due Date','Status']},
compliance:{'Client Screening':['Client','Client Type','KYC','AML / Sanctions','Risk','Reviewer','Decision','Action']},
custody:{'All Reconciliations':['Account','Internal','External','Difference','Owner','Status'], 'Client Funds':['Client','Portfolio','Ledger','External','Break','Status'], 'Custodian Cash':['Custodian','Account','Ledger','Statement','Break','Status'], 'Securities':['Security','ISIN','Internal Qty','External Qty','Break','Status'], 'Income / Profit':['Source','Expected','Accrued','Received','Outstanding','Status']}
};
function openModuleSubTab(pageId,index){
const page=document.getElementById(pageId);
if(!page)return;
const buttons=[...page.querySelectorAll('.tabs > button')];
if(index<0||index>=buttons.length)return;
const key=Object.keys(tabData[pageId]||{})[index]||buttons[index].innerText.trim();
buttons.forEach((b,i)=>{b.classList.toggle('on',i===index);b.setAttribute('aria-selected',i===index?'true':'false');});
renderTabTable(page,key);
if(pageId==='property'||pageId==='financing'){
page.dataset.activeStage=key;
const stage=page.querySelector('#'+pageId+'Stage'); if(stage)stage.textContent=key;
page.querySelectorAll('.lifecycle-step').forEach(b=>b.classList.toggle('active',b.dataset.step===key));
}
toast(key+' opened');
}
function activateTabs(container){
const buttons=[...container.querySelectorAll(':scope > .tabs > button')];
if(!buttons.length)return;
buttons.forEach((b,i)=>{
b.dataset.tabKey=Object.keys(tabData[container.id]||{})[i]||b.innerText.trim();
b.type='button'; b.setAttribute('aria-selected',b.classList.contains('on')?'true':'false');
b.addEventListener('click',()=>{
const key=b.dataset.tabKey;
buttons.forEach(x=>{x.classList.remove('on');x.setAttribute('aria-selected','false')});
b.classList.add('on'); b.setAttribute('aria-selected','true');
if(key)renderTabTable(container,key);
toast(b.innerText.trim()+' tab opened');
});
});
}
function contextActions(page,key){
const host=page.querySelector('#'+(page.id==='property'?'propertyContextActions':'financingContextActions')); if(!host)return;
const map={
property:{'Properties':['Add Property','property'],'Tenants & Leases':['Add Lease','lease'],'Documents':['Add Document','propertyDocument'],'Rent Collection':['Create Rent Invoice','propertyInvoice','Record Rent Payment','propertyPayment'],'Expenses':['Add Expense','propertyExpense'],'Valuations':['Add Valuation','propertyValuation']},
financing:{'Facilities':['New Financing','financing'],'Repayment Schedule':['Generate Schedule','generateRepaymentSchedule'],'Security':['Add Security','financingSecurity'],'Documents':['Add Document','financingDocument'],'Collections':['Record Collection','financingCollection']}
};
const items=(map[page.id]||{})[key]||[];host.innerHTML='';
for(let i=0;i<items.length;i+=2){const label=items[i],action=items[i+1];const b=document.createElement('button');b.className=i===0?'secondary':'primary';b.textContent='＋ '+label;if(action==='generateRepaymentSchedule')b.onclick=()=>{renderTabTable(page,'Repayment Schedule');toast('Repayment schedule generated from facility terms')};else b.onclick=()=>openForm(action);host.appendChild(b)}
}
function renderTabTable(page,key){
const data=tabData[page.id]?.[key]; if(!data)return;
const table=page.querySelector('table'); if(!table)return;
let info=page.querySelector('.section-tab-info');
if(!info){info=document.createElement('div');info.className='section-tab-info';table.parentNode.insertBefore(info,table);}
const desc={
'Properties':'Property register, occupancy, rent performance and next valuation.',
'Tenants & Leases':'Tenants, lease dates, annual rent and rent-receiving account.',
'Documents':'Property or financing documents, versions, expiry dates and status.',
'Rent Collection':'Rent invoices, payments received and outstanding balances.',
'Expenses':'Property operating expenses, approvals and payment status.',
'Valuations':'Valuation history, changes in value and next valuation date.',
'Facilities':'Financing facilities, principal, profit rate, maturity and status.',
'Repayment Schedule':'Scheduled instalments, due dates, profit and remaining balance.',
'Security':'Collateral, value, haircut, coverage, expiry and perfection status.',
'Collections':'Repayments received and collection status.'
};
info.innerHTML='<b>'+String(key).replace(/[&<>]/g,'')+'</b><span>'+String(desc[key]||'Manage records in this section.').replace(/[&<>]/g,'')+'</span>';
const rows={
'RBA Statutory Limits':rbaLimits
};
const fallback=[];
const staticKey=key==='Documents'?(page.id==='property'?'Property Documents':'Financing Documents'):key;
let actualRows=rows[staticKey]||rows[key]||fallback;
if(key==='Tenants & Leases' && store.leases.length) actualRows=store.leases.map(x=>[x.tenant,x.property,x.start,x.end,money(x.rent),x.frequency,x.custodian+' / '+x.account,'Active']);
if(key==='Documents' && page.id==='property' && store.propertyDocuments.length) actualRows=store.propertyDocuments.map(x=>[x.property,x.type,x.document,x.version,x.uploaded,x.expiry,x.status]);
if(key==='Rent Collection' && store.propertyInvoices.length) actualRows=store.propertyInvoices.map(x=>[x.invoice,x.period,x.tenant,x.property,money(x.billed),money(x.collected),money(Math.max(0,x.billed-x.collected)),x.status]);
if(key==='Expenses' && store.propertyExpenses.length) actualRows=store.propertyExpenses.map(x=>[x.date,x.property,x.category,x.description,money(x.amount),x.approval,x.status]);
if(key==='Valuations' && store.propertyValuations.length) actualRows=store.propertyValuations.map(x=>[x.property,x.date,x.valuer,money(x.previous),money(x.current),x.previous?(((x.current-x.previous)/x.previous)*100).toFixed(1)+'%':'—',x.next]);
if(key==='Repayment Schedule' && store.financings.length) actualRows=store.financings.flatMap(x=>{const n=Math.max(1,Number(x.repayments)||1);const freq=x.frequency||'Monthly';const start=x.firstDue||today();const totalProfit=((Number(x.principal)||0)*(Number(x.rate)||0))/100;const principal=(Number(x.principal)||0)/n;const profit=totalProfit/n;return Array.from({length:Math.min(n,24)},(_,i)=>{const d=new Date(start+'T00:00:00');const months=freq==='Quarterly'?3:freq==='Semi-Annual'?6:freq==='Annual'?12:1;d.setMonth(d.getMonth()+months);const due=d.toISOString().slice(0,10);const balance=Math.max(0,(Number(x.principal)||0)-principal(i+1));return [x.ref,(i+1)+' / '+n,due,money(principal),money(profit),money(principal+profit),money(balance),i===0?'Due':'Scheduled'];});});
if(key==='Security' && store.financingSecurities.length) actualRows=store.financingSecurities.map(x=>[x.facility,x.type,x.description,money(x.value),x.haircut+'%',x.coverage+'%',x.expiry,x.status]);
if(key==='Documents' && page.id==='financing' && store.financingDocuments.length) actualRows=store.financingDocuments.map(x=>[x.facility,x.type,x.document,x.version,x.uploaded,x.expiry,x.status]);
table.innerHTML='<thead><tr>'+data.map(x=>'<th>'+x+'</th>').join('')+'</tr></thead><tbody>'+(actualRows.length?actualRows.map(r=>'<tr>'+r.map(x=>'<td>'+x+'</td>').join('')+'</tr>').join(''):'<tr class="empty-row"><td colspan="'+data.length+'" class="empty">No records yet — use the ＋ button above to add the first one.</td></tr>')+'</tbody>';
contextActions(page,key);
}
['property','financing','custody'].forEach(id=>{const p=document.getElementById(id);if(p){activateTabs(p);if(id==='property')contextActions(p,'Properties');if(id==='financing')contextActions(p,'Facilities')}});
const rbaLimits=[
['Cash and demand deposits','5%'],['Fixed / time / certificate deposits','30%'],['Listed corporate bonds, mortgage bonds and approved fixed income / CIS','20%'],['Commercial paper, non-listed bonds and other rated private-company debt','10%'],['EAC government securities / infrastructure bonds / qualifying EAC CIS','90% (100% for schemes receiving statutory contributions)'],['Quoted equities and qualifying CIS / ETFs / GDRs','70%'],['Unlisted shares and equity instruments','5%'],['Offshore bank deposits, government securities, listed equities and rated corporate bonds / CIS','15%'],['Immovable property in Kenya','30%'],['Guaranteed funds','100%'],['Exchange-traded derivatives approved by CMA','5%'],['Listed Kenyan REITs','30%'],['Private Equity & Venture Capital','10%'],['Infrastructure / affordable housing debt instruments under the applicable framework','10%'],['Any other assets','10%']
];
function renderRbaLimits(){const page=document.getElementById('risk');if(!page)return;const tabs=page.querySelector('.tabs');if(!tabs)return;const btn=[...tabs.querySelectorAll('button')][1];if(btn.dataset.rbaReady)return;btn.dataset.rbaReady='1';btn.addEventListener('click',()=>{const table=page.querySelector('table');table.innerHTML='<thead><tr><th>RBA Asset Class</th><th>Statutory Maximum</th><th>Internal Limit</th><th>Status</th></tr></thead><tbody>'+rbaLimits.map(x=>'<tr><td>'+x[0]+'</td><td>'+x[1]+'</td><td><input class="rba-limit-input" value="'+x[1].split(' ')[0]+'" style="width:90px;padding:6px;border:1px solid var(--line);border-radius:6px"></td><td><span class="pill pg">Configured</span></td></tr>').join('')+'</tbody>';toast('RBA statutory limits loaded');});}
renderRbaLimits();
function activateComplianceRiskTabs(pageId){const page=document.getElementById(pageId);if(!page)return;const buttons=[...page.querySelectorAll(':scope > .card .tabs button')];buttons.forEach((b,i)=>b.addEventListener('click',()=>{buttons.forEach(x=>x.classList.remove('on'));b.classList.add('on');const key=(tabData[pageId]&&Object.keys(tabData[pageId])[i]);if(key){renderTabTable(page,key);if(pageId==='risk'&&key==='RBA Statutory Limits')renderRbaLimits();}toast(b.innerText.trim()+' tab selected')}));}
activateComplianceRiskTabs('risk');activateComplianceRiskTabs('shariah');

/* Accounting tabs already have panels; keep their state and refresh derived values. */
function showAcc(key){document.querySelectorAll('.accounting-tabs button').forEach(b=>b.classList.toggle('on',b.dataset.acc===key));document.querySelectorAll('.acc-panel').forEach(p=>p.classList.toggle('hidden',p.dataset.panel!==key));const labels={home:'Accounting Overview',banking:'Banking',receivables:'Accounts Receivable',payables:'Accounts Payable',journals:'Journal Entries',funds:'Client Funds Ledger',transactions:'Transaction Ledger',statements:'Client Statements',investments:'Investment Accounting',recon:'Reconciliation',gl:'General Ledger',pl:'P&L',tb:'Trial Balance',bs:'Balance Sheet',coa:'Chart of Accounts'};toast((labels[key]||key)+' opened')}
document.querySelectorAll('.accounting-tabs button').forEach(b=>b.addEventListener('click',()=>showAcc(b.dataset.acc)));
/* ---------------- Contextual forms ---------------- */
const configs={
client:{title:'Add Client',fields:[['Client Name','text'],['Client Type','select:Institutional|Pension|Corporate|Private Wealth'],['Base Currency','select:KES|USD|GBP|EUR'],['Risk Profile','select:Low|Medium|High'],['KYC Status','select:Complete|Pending KYC'],['Initial AUM','number']]},
portfolio:{title:'Create Portfolio',fields:[['Portfolio Name','text'],['Client','dselect:clients'],['Mandate','select:Balanced Shariah|Income|USD Income|Real Estate|Specialised Mandate'],['Base Currency','select:KES|USD|GBP|EUR'],['Custodian','select:Absa Custody|BOA Custody|NCBA|KCB|Co-operative Bank'],['Opening AUM','number']]},
ips:{title:'New IPS / Mandate',fields:[['IPS Reference','text'],['Portfolio','text'],['Minimum Cash %','number'],['Sukuk Maximum %','number'],['Property Maximum %','number'],['Financing Maximum %','number'],['Review Date','date']]},
opportunity:{title:'New Investment Opportunity',fields:[['Opportunity','text'],['Asset Class','select:Sukuk|Property|Wakala Fixed Deposit|Mansa X|Private Financing'],['Target Amount','number'],['Currency','select:KES|USD|GBP|EUR'],['Client / Portfolio','text'],['Stage','select:New|Under Review|Awaiting Approval']]},
property:{title:'Add Property',fields:[['Property Name','text'],['Location','text'],['Acquisition Value','number'],['Current Value','number'],['Occupancy %','number'],['Rent YTD','number'],['Next Valuation','date']]},
propertyDocument:{title:'Add Property Document',fields:[['Property','dselect:properties'],['Document Type','select:Title Deed|Lease Agreement|Tenant KYC|Valuation Report|Insurance|Rates / Tax Certificate|Property Management Agreement|Other'],['Document','text'],['Version','text'],['Uploaded','date'],['Expiry','date'],['Status','select:Current|Pending|Expired|Superseded']]},
propertyInvoice:{title:'Create Rent Invoice',fields:[['Invoice Number','text'],['Period','month'],['Tenant','dselect:tenants'],['Property','dselect:properties'],['Rent Amount','number'],['Due Date','date'],['Status','select:Issued|Part Paid|Paid|Overdue']]},
propertyPayment:{title:'Record Rent Payment',fields:[['Invoice Number','text'],['Payment Date','date'],['Amount Collected','number'],['Payment Method','select:Bank Transfer|M-Pesa|Cash|Other'],['Reference','text']]},
propertyExpense:{title:'Add Property Expense',fields:[['Expense Date','date'],['Property','dselect:properties'],['Category','select:Repairs|Utilities|Rates & Taxes|Insurance|Property Management|Security|Cleaning|Other'],['Description','text'],['Amount','number'],['Approval','select:Pending|Approved|Rejected'],['Status','select:Draft|Posted|Paid']]},
propertyValuation:{title:'Add Property Valuation',fields:[['Property','dselect:properties'],['Valuation Date','date'],['Valuer','text'],['Previous Value','number'],['Current Value','number'],['Next Valuation','date']]},
financingSecurity:{title:'Add Financing Security',fields:[['Facility','dselect:facilities'],['Security Type','select:Property Charge|Guarantee|Assignment|Receivables|Shares|Cash Collateral|Other'],['Description','text'],['Value','number'],['Haircut %','number'],['Coverage %','number'],['Expiry','date'],['Status','select:Valid|Pending Perfection|Expired|Released']]},
financingDocument:{title:'Add Financing Document',fields:[['Facility','dselect:facilities'],['Document Type','select:Facility Agreement|Offer Letter|Security Document|Valuation|Insurance|KYC|Shariah Approval|Other'],['Document','text'],['Version','text'],['Uploaded','date'],['Expiry','date'],['Status','select:Current|Pending|Expired|Superseded']]},
financingCollection:{title:'Record Financing Collection',fields:[['Collection Date','date'],['Facility','dselect:facilities'],['Client','text'],['Amount','number'],['Type','select:Principal|Profit|Principal + Profit|Penalty / Other'],['Status','select:Posted|Pending Reconciliation|Reversed']]},
lease:{title:'Add Property Lease',fields:[['Property','dselect:properties'],['Tenant','text'],['Lease Start','date'],['Lease End','date'],['Annual Rent','number'],['Rent Frequency','select:Monthly|Quarterly|Semi-Annual|Annual'],['Rent Receiving Custodian','select:Absa Custody|BOA Custody|NCBA|KCB|Co-operative Bank'],['Rent Receiving Account','text']]},
sukuk:{title:'Buy / Sell Sukuk',fields:[['ISIN','text'],['Issuer','text'],['Transaction','select:Buy|Sell'],['Currency','select:USD|KES|GBP|EUR'],['Face Value','number'],['Pricing Basis','select:Clean Price|Dirty Price'],['Price (% of nominal)','number'],['Coupon Rate %','number'],['Coupon Frequency','select:Semi-annual|Annual|Quarterly'],['Day-Count Basis','select:Actual/360|Actual/365|30/360'],['Trade / Settlement Date','date'],['Last Coupon Date','date'],['Accrued Profit Override (optional)','number'],['Yield %','number'],['Maturity','date'],['Custodian','select:Absa Custody|BOA Custody|NCBA|KCB|Co-operative Bank']]},
fd:{title:'New Wakala Fixed Deposit',fields:[['Placement Reference','text'],['Bank','text'],['Principal','number'],['Rate %','number'],['Start Date','date'],['Maturity Date','date'],['Currency','select:KES|USD|GBP|EUR'],['Custodian','select:Absa Custody|BOA Custody|NCBA|KCB|Co-operative Bank'],['Custodian Account','text']]},
mansa:{title:'New Special Fund',fields:[['Fund Name','text'],['Special Fund Type','select:Mansa X|Private Equity Fund|Infrastructure Fund|Real Assets Fund|Other Approved Special Fund'],['Underlying Asset','text'],['Client / Portfolio','text'],['Amount','number'],['Currency','select:KES|USD|GBP|EUR'],['Expected Profit','number'],['Exit Date','date']]},
financing:{title:'New Private Financing',fields:[['Facility Reference','text'],['Client','dselect:clients'],['Structure','select:Murabaha|Ijara|Musharakah|Other Approved Structure'],['Principal','number'],['Profit Rate %','number'],['Start Date','date'],['Maturity Date','date'],['Number of Repayments','number'],['Repayment Frequency','select:Monthly|Quarterly|Semi-Annual|Annual'],['First Repayment Date','date'],['Security','text']]},
order:{title:'New Order',fields:[['Order Reference','text'],['Client / Portfolio','text'],['Investment','text'],['Side','select:Buy|Sell'],['Quantity / Face','number'],['Price','number'],['Currency','select:KES|USD|GBP|EUR']]},
receipt:{title:'Record Receipt',fields:[['Client','text'],['Portfolio','text'],['Amount','number'],['Currency','select:KES|USD|GBP|EUR'],['Reference','text'],['Value Date','date'],['Narration','text']]},
kyc:{title:'New Client Compliance Screening',fields:[['Client Name','text'],['Client Type','select:Institutional|Pension|Corporate|Private Wealth'],['KYC Status','select:Pending|Complete|Exception'],['AML / Sanctions','select:Pending|Clear|Potential Match|Escalate'],['Risk Rating','select:Low|Medium|High|Critical'],['Reviewer','text'],['Review Date','date'],['Approval Decision','select:Pending|Approved|Rejected|Conditional']]},
shariah:{title:'Compliance Screening',fields:[['Client / Investment','text'],['Reference','text'],['Reviewer','text'],['Review Date','date'],['Decision','select:Pending|Approved|Exception']]},
risk:{title:'Add Risk Rule',fields:[['Risk Type','select:Market|Credit|Liquidity|Counterparty|Concentration|Currency / FX|Operational|Settlement|Valuation|Regulatory / Compliance|Shariah|Fraud|Cyber / Technology|Reputational|ESG'],['Portfolio','dselect:portfoliosAll'],['Rule','text'],['Limit %','number'],['Monitoring Frequency','select:Real-time|Daily|Weekly|Monthly|Quarterly'],['Action on Breach','select:Block Transaction|Escalate|Alert Only|Approval Required']]},
transaction:{title:'New Transaction',fields:[['Transaction Type','select:Receipt|Investment|Profit|Fee|Withdrawal|Transfer'],['Transaction Date','date'],['Client','dselect:clients'],['Portfolio','dselect:portfolios'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Reference','text'],['FX Rate to Base','number'],['Narration','text']]},
accountingInvoice:{title:'Create Accounting Invoice',fields:[['Invoice Number','text'],['Customer / Client','text'],['Invoice Date','date'],['Due Date','date'],['Income Account','select:4000 Rental Income|4400 Management Fee Income|4900 Other Income'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Description','text']]},
accountingReceipt:{title:'Receive Customer / Client Payment',fields:[['Receipt Reference','text'],['Customer / Client','text'],['Payment Date','date'],['Deposit Account','select:1000 Cash — Absa|1001 Cash — Bank of Africa|1002 Cash — NCBA|1010 Client Money'],['Invoice / Reference','text'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Narration','text']]},
accountingBill:{title:'Enter Bill',fields:[['Bill Number','text'],['Supplier','text'],['Bill Date','date'],['Due Date','date'],['Expense Account','select:5000 Operating Expenses|5100 Property Expenses|5200 Professional Fees|5300 Bank Charges'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Description','text']]},
accountingBillPayment:{title:'Pay Bill',fields:[['Payment Reference','text'],['Supplier','text'],['Payment Date','date'],['Bank / Custodian Account','select:1000 Cash — Absa|1001 Cash — Bank of Africa|1002 Cash — NCBA|1010 Client Money'],['Bill Number','text'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Narration','text']]},
accountingDeposit:{title:'Record Deposit',fields:[['Deposit Reference','text'],['Deposit Date','date'],['Bank / Custodian Account','select:1000 Cash — Absa|1001 Cash — Bank of Africa|1002 Cash — NCBA|1010 Client Money'],['Source','text'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['GL / Offset Account','select:2100 Client Funds|4000 Rental Income|4100 Sukuk Profit Income|4300 Murabaha Profit Income'],['Narration','text']]},
accountingJournal:{title:'New Journal Entry',fields:[['Journal Number','text'],['Journal Date','date'],['Source','select:Manual|Property|Investment|Client Funds|Financing|Compliance'],['Debit Account','select:1000 Cash — Absa|1100 Rent Receivable|1200 Sukuk Investments|1300 Murabaha Receivable|5000 Operating Expenses'],['Credit Account','select:1000 Cash — Absa|2100 Client Funds|4000 Rental Income|4100 Sukuk Profit Income|4300 Murabaha Profit Income|5000 Operating Expenses'],['Currency','select:KES|USD|GBP|EUR'],['Amount','number'],['Narration','text']]}
};
let formContext=null;
/* Dynamic option lists: these read the live store, so once you add a client, property, etc. it becomes
selectable everywhere it's referenced — no more fixed demo lists. /
const dynamicSource={
clients:()=>store.clients.map(x=>x.name).filter(Boolean),
portfolios:()=>store.portfolios.map(x=>x.name).filter(Boolean),
portfoliosAll:()=>['All Portfolios',...store.portfolios.map(x=>x.name).filter(Boolean)],
properties:()=>store.properties.map(x=>x.name).filter(Boolean),
tenants:()=>store.leases.map(x=>x.tenant).filter(Boolean),
facilities:()=>store.financings.map(x=>x.ref).filter(Boolean)
};
function openForm(type,preset={}){
formContext=type;const c=configs[type]||configs.transaction;
let m=document.getElementById('genericModal');
if(!m){m=document.createElement('div');m.id='genericModal';m.className='modal';document.body.appendChild(m)}
m.innerHTML='<div class="modalbox"><button class="secondary" style="float:right" onclick="closeForm()">Close</button><h2>'+c.title+'</h2><div class="sub">Enter unique information. The record will immediately appear in the relevant register and audit trail.</div><div class="form">'+c.fields.map((f,i)=>{let parts=f[1].split(':');let control=parts[0];let val=preset[f[0]]||'';if(control==='select')return '<div class="field"><label>'+f[0]+'</label><select data-key="f'+i+'">'+parts.slice(1).join(':').split('|').map(o=>'<option '+(o===val?'selected':'')+'>'+o+'</option>').join('')+'</select></div>';if(control==='dselect'){const opts=(dynamicSource[parts[1]]?dynamicSource[parts[1]]():[]);const optionsHtml=opts.length?opts.map(o=>'<option '+(o===val?'selected':'')+'>'+o+'</option>').join(''):'<option value="">— none added yet, type it on the relevant page first —</option>';return '<div class="field"><label>'+f[0]+'</label><select data-key="f'+i+'">'+optionsHtml+'</select></div>'}return '<div class="field"><label>'+f[0]+'</label><input data-key="f'+i+'" type="'+control+'" value="'+String(val).replaceAll('"','&quot;')+'" placeholder="Enter '+f[0].toLowerCase()+'"></div>'}).join('')+'</div><div class="modal-actions"><button class="secondary" onclick="closeForm()">Cancel</button><button class="primary" onclick="submitForm()">Save Record</button></div></div>';
m.classList.add('show');
const dateInput=[...m.querySelectorAll('input[type=date]')].find(x=>!x.value);if(dateInput)dateInput.value=today();
if(type==='sukuk')initSukukForm(m,c);
}
function closeForm(){document.getElementById('genericModal')?.classList.remove('show');window._editingTxn=null}
function valuesFromForm(){const c=configs[formContext]||configs.transaction;const out={};c.fields.forEach((f,i)=>out[f[0]]=document.querySelector('#genericModal [data-key="f'+i+'"]')?.value||'');return out}
function nextId(type,prefix){store.seq[type]=(store.seq[type]||0)+1;return prefix+'-'+String(store.seq[type]).padStart(4,'0')}
function submitForm(){const v=valuesFromForm();if(window._editingTxn)v.__editId=window._editingTxn;const type=formContext;
if(type==='transaction'||type==='receipt'){saveTransaction(v,type);closeForm();return}
const mapping={client:['clientsTable',['Client ID','Client','Type','Portfolios','AUM','KYC','Risk','Status']],portfolio:['funds',null],ips:['ips',null],opportunity:['pipeline',null],property:['property',null],sukuk:['sukuk',null],fd:['fd',null],mansa:['mansa',null],financing:['financing',null],order:['orders',null],shariah:['shariah',null]};
if(type.startsWith('accounting')){saveAccountingAction(type,v);closeForm();return;}
if(type==='client'){const id=nextId('client','CL');store.clients.push({id,name:v['Client Name'],type:v['Client Type']});appendRow('clientsTable',[id,v['Client Name'],v['Client Type'],0,'KSh '+money(v['Initial AUM']),v['KYC Status'],v['Risk Profile'],'Active']);}
else if(type==='portfolio'){store.portfolios.push({name:v['Portfolio Name'],client:v['Client']});appendRow('funds', ['<b>'+v['Portfolio Name']+'</b>',v['Client'],v['Mandate'],v['Base Currency'],money(v['Opening AUM'],v['Base Currency']),v['Custodian'],'Daily','Active']);}
else if(type==='ips'){appendRow('ips',[v['IPS Reference'],v['Portfolio'],v['Minimum Cash %']+'%',v['Sukuk Maximum %']+'%',v['Property Maximum %']+'%',v['Financing Maximum %']+'%',v['Review Date'],'Active']);}
else if(type==='opportunity'){store.opportunities.push({name:v['Opportunity'],stage:v['Stage']});const box=document.querySelector('#pipeline .grid.g3');const cards=[...(box?.querySelectorAll(':scope > .card')||[])];const card=cards.find(c=>c.querySelector('h3')?.textContent.trim()===v['Stage'])||cards[0];if(card){card.querySelector('.empty')?.remove();const d=document.createElement('div');d.className='alert';d.innerHTML=v['Opportunity']+' <span class="muted">('+v['Asset Class']+')</span> <b>'+money(v['Target Amount'],v['Currency'])+'</b>';card.appendChild(d)}}
else if(type==='property'){store.properties.push({name:v['Property Name']});appendRow('property',[v['Property Name'],v['Location'],money(v['Acquisition Value']),money(v['Current Value']),v['Occupancy %']+'%',money(v['Rent YTD']),v['Next Valuation']]);}
else if(type==='propertyDocument'){store.propertyDocuments.push({property:v['Property'],type:v['Document Type'],document:v['Document'],version:v['Version'],uploaded:v['Uploaded'],expiry:v['Expiry'],status:v['Status']});renderTabTable(document.getElementById('property'),'Documents');}
else if(type==='propertyInvoice'){store.propertyInvoices.push({invoice:v['Invoice Number']||nextId('txn','INV'),period:v['Period'],tenant:v['Tenant'],property:v['Property'],billed:Number(v['Rent Amount'])||0,collected:0,status:v['Status']||'Issued'});renderTabTable(document.getElementById('property'),'Rent Collection');}
else if(type==='propertyPayment'){const inv=store.propertyInvoices.find(x=>x.invoice===v['Invoice Number']);if(inv){inv.collected+=Number(v['Amount Collected'])||0;inv.status=inv.collected>=inv.billed?'Paid':'Part Paid';renderTabTable(document.getElementById('property'),'Rent Collection');}else toast('Invoice not found — payment not allocated');}
else if(type==='propertyExpense'){store.propertyExpenses.push({date:v['Expense Date'],property:v['Property'],category:v['Category'],description:v['Description'],amount:Number(v['Amount'])||0,approval:v['Approval'],status:v['Status']});renderTabTable(document.getElementById('property'),'Expenses');}
else if(type==='propertyValuation'){store.propertyValuations.push({property:v['Property'],date:v['Valuation Date'],valuer:v['Valuer'],previous:Number(v['Previous Value'])||0,current:Number(v['Current Value'])||0,next:v['Next Valuation']});renderTabTable(document.getElementById('property'),'Valuations');}
else if(type==='financingSecurity'){store.financingSecurities.push({facility:v['Facility'],type:v['Security Type'],description:v['Description'],value:Number(v['Value'])||0,haircut:Number(v['Haircut %'])||0,coverage:Number(v['Coverage %'])||0,expiry:v['Expiry'],status:v['Status']});renderTabTable(document.getElementById('financing'),'Security');}
else if(type==='financingDocument'){store.financingDocuments.push({facility:v['Facility'],type:v['Document Type'],document:v['Document'],version:v['Version'],uploaded:v['Uploaded'],expiry:v['Expiry'],status:v['Status']});renderTabTable(document.getElementById('financing'),'Documents');}
else if(type==='financingCollection'){appendRow('financing',[v['Collection Date'],v['Facility'],v['Client'],money(v['Amount']),v['Type'],v['Status']]);renderTabTable(document.getElementById('financing'),'Collections');}
else if(type==='lease'){store.leases.push({tenant:v['Tenant'],property:v['Property'],start:v['Lease Start'],end:v['Lease End'],rent:Number(v['Annual Rent'])||0,frequency:v['Rent Frequency'],custodian:v['Rent Receiving Custodian'],account:v['Rent Receiving Account']});renderTabTable(document.getElementById('property'),'Tenants & Leases');}
else if(type==='sukuk'){if(!addSukuk(v))return;}
else if(type==='fd'){addFixedDeposit(v);}
else if(type==='mansa'){appendRow('mansa',[nextId('mansa','SF'),v['Fund Name'],v['Special Fund Type'],v['Client / Portfolio'],v['Underlying Asset'],money(v['Amount'],v['Currency']),money(v['Amount']+Number(v['Expected Profit']||0),v['Currency']),money(v['Expected Profit'],v['Currency']),v['Exit Date'],'Pending']);}
else if(type==='financing'){store.financings.push({ref:v['Facility Reference'],client:v['Client'],structure:v['Structure'],principal:Number(v['Principal'])||0,rate:v['Profit Rate %'],repayments:Number(v['Number of Repayments'])||1,frequency:v['Repayment Frequency'],firstDue:v['First Repayment Date'],security:v['Security']});if(v['Security'])store.financingSecurities.push({facility:v['Facility Reference'],type:'Other',description:v['Security'],value:0,haircut:0,coverage:0,expiry:v['Maturity Date'],status:'Pending Perfection'});store.financingDocuments.push({facility:v['Facility Reference'],type:'Facility Agreement',document:v['Facility Reference']+' Facility Agreement',version:'v1',uploaded:today(),expiry:v['Maturity Date'],status:'Current'});appendRow('financing',[v['Facility Reference'],v['Client'],v['Structure'],money(v['Principal']),money(v['Principal']),v['Profit Rate %']+'%',v['Number of Repayments'],v['Number of Repayments'],v['First Repayment Date'], 'Pending']);renderTabTable(document.getElementById('financing'),'Repayment Schedule');}
else if(type==='order'){appendRow('orders',[v['Order Reference']||nextId('order','ORD'),v['Client / Portfolio'],v['Investment'],v['Side'],money(v['Quantity / Face'],v['Currency']),'User','Pending','<span class="pill pa">Awaiting Approval</span>']);}
else if(type==='kyc'){const t=document.querySelector('#shariah table tbody');if(t){const tr=document.createElement('tr');tr.innerHTML='<td>'+v['Client Name']+'</td><td>'+v['Client Type']+'</td><td><span class="pill '+(v['KYC Status']==='Complete'?'pg':'pa')+'">'+v['KYC Status']+'</span></td><td>'+v['AML / Sanctions']+'</td><td>'+v['Risk Rating']+'</td><td>'+v['Reviewer']+'</td><td><span class="pill pa">'+v['Approval Decision']+'</span></td><td>Review</td>';t.prepend(tr);}}
else if(type==='risk'){appendRow(document.querySelector('#risk .card:last-child'),[v['Portfolio'],v['Risk Type'],v['Rule'],v['Limit %']+'%','—',v['Limit %']+'%','<span class="pill pg">Configured</span>']);}
else if(type==='shariah'){appendRow('shariah',[v['Client / Investment'],v['Reference'],v['Reviewer'],v['Review Date'],v['Decision']]);}
addAudit('Created '+(configs[type]?.title||type),nextId('txn','REC'));toast((configs[type]?.title||'Record')+' saved — table updated with your entry');
closeForm();
}
/* ---------- Sukuk: clean-price OR dirty-price purchase capture ---------- */
const SK_PPY={'Semi-annual':2,'Annual':1,'Quarterly':4};
const SK_MON=['Jan','Feb','Mar','Apr','May','Jun','Jul','Aug','Sep','Oct','Nov','Dec'];
const skR2=x=>Math.round((x+(x<0?-1:1)*1e-9)*100)/100;
const skEsc=s=>String(s??'').replace(/[&<>"']/g,m=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[m]));
const skUTC=s=>new Date(s+'T00:00:00Z');
function skDate(s){if(!s)return '—';const d=skUTC(s);return d.getUTCDate()+' '+SK_MON[d.getUTCMonth()]+' '+d.getUTCFullYear()}
function skDays(a,b,basis){
if(!a||!b)return 0;const A=skUTC(a),B=skUTC(b);
if(basis==='30/360'){const d1=Math.min(A.getUTCDate(),30);let d2=B.getUTCDate();if(d2===31&&d1>=30)d2=30;return (B.getUTCFullYear()-A.getUTCFullYear())*360+(B.getUTCMonth()-A.getUTCMonth())*30+(d2-d1)}
return Math.round((B-A)/864e5);
}
function skAddMonths(iso,n){const d=skUTC(iso),day=d.getUTCDate(),t=new Date(Date.UTC(d.getUTCFullYear(),d.getUTCMonth()+n,1)),dim=new Date(Date.UTC(t.getUTCFullYear(),t.getUTCMonth()+1,0)).getUTCDate();t.setUTCDate(Math.min(day,dim));return t.toISOString().slice(0,10)}
/* One calculation engine for both pricing bases.
Clean basis: Clean value = Face × Price/100 ; Dirty = Clean + Accrued
Dirty basis: Dirty = Face × Price/100 ; Clean = Dirty − Accrued /
function sukukCalc(v){
const face=Number(v.face)||0,price=Number(v.price)||0,rate=Number(v.rate)||0,ppy=SK_PPY[v.freq]||2,basis=v.dayCount||'Actual/360',yr=basis==='Actual/365'?365:360;
const days=(v.last&&v.trade)?skDays(v.last,v.trade,basis):0,ov=Number(v.override)||0;
const accrued=ov>0?skR2(ov):skR2(facerate/100days/yr),pricing=v.pricing==='Dirty Price'?'Dirty Price':'Clean Price';
let cleanVal,dirty;
if(pricing==='Dirty Price'){dirty=skR2(faceprice/100);cleanVal=skR2(dirty-accrued)}else{cleanVal=skR2(faceprice/100);dirty=skR2(cleanVal+accrued)}
const coupon=skR2(facerate/100/ppy);
return {face,price,rate,ppy,basis,yr,days,accrued,override:ov>0,pricing,cleanVal,dirty,cleanPx:face?cleanVal/face100:0,dirtyPx:face?dirty/face100:0,coupon,own:skR2(coupon-accrued),monthly:skR2(facerate/100/12),annual:skR2(facerate/100),next:v.last?skAddMonths(v.last,12/ppy):'',last:v.last||'',trade:v.trade||'',ccy:v.ccy||'USD',buy:v.side!=='Sell'};
}
function skBreakdown(c){
const m=x=>money(x,c.ccy),px=x=>String(+(x||0).toFixed(3)),L=(a,b,note)=>'<div class="metric-line"><span>'+a+(note?' <span class="muted">'+note+'</span>':'')+'</span><b>'+b+'</b></div>',ent='<span class="pill pb">entered</span>',der='<span class="pill pc">derived</span>',dirtyIn=c.pricing==='Dirty Price',side=c.buy?'Paid':'Received';
const warn=[];
if(c.last&&c.trade&&c.trade<c.last)warn.push('Trade date is before the last coupon date.');
if(c.next&&c.trade&&c.trade>c.next)warn.push('Trade date is after the next coupon date ('+skDate(c.next)+') — update the last coupon date.');
if(c.own<0)warn.push('Accrued profit is larger than the full coupon — check the dates / override.');
if(dirtyIn&&c.cleanVal<0)warn.push('Dirty price is lower than accrued profit — check the price.');
return (warn.length?warn.map(w=>'<div class="alert" style="border-color:#efc7c7;color:#a13d3d">⚠ '+w+'</div>').join(''):'')+
'<div class="split"><div><div class="section-title">PRICE &amp; VALUE</div>'+
L('Pricing basis',dirtyIn?'Dirty price':'Clean price')+
L('Clean price (%)',px(c.cleanPx),dirtyIn?der:ent)+
L('Clean value (= Nominal × Clean Price ÷ 100)',m(c.cleanVal),dirtyIn?'<span class="muted">= dirty − accrued</span>':'')+
'<div class="section-title">ACCRUED PROFIT &amp; DIRTY (SETTLEMENT) PRICE</div>'+
L('Last coupon date',skDate(c.last))+L('Trade / settlement date',skDate(c.trade))+
L('Days accrued ('+c.basis+')',c.days)+
L('Accrued profit at '+(c.buy?'purchase':'sale'),m(c.accrued),c.override?'<span class="muted">per source</span>':'<span class="muted">Nominal × Rate × Days ÷ '+c.yr+'</span>')+
L('Dirty (settlement) amount '+side.toLowerCase(),'<span style="color:var(--gold)">'+m(c.dirty)+'</span>',dirtyIn?ent:'<span class="muted">= clean value + accrued</span>')+
L('Implied dirty price (% of nominal)',px(c.dirtyPx),dirtyIn?ent:der)+'</div>'+
'<div><div class="section-title">PROFIT GOING FORWARD (post-'+(c.buy?'purchase':'sale')+')</div>'+
L('Next coupon date',skDate(c.next))+
L('Full coupon receivable (= Nominal × Rate ÷ '+c.ppy+')',m(c.coupon))+
L('Of which: recovery of accrued profit paid',m(c.accrued))+
L('Of which: SIBK own profit earned in first period',m(c.own),'<span class="muted">= coupon − accrued recovered</span>')+
L('Steady-state avg monthly profit (= Nominal × Rate ÷ 12)',m(c.monthly))+
L('Annual coupon income',m(c.annual))+'</div></div>';
}
function initSukukForm(m,c){
const el=n=>m.querySelector('[data-key="f'+c.fields.findIndex(f=>f[0]===n)+'"]'),form=m.querySelector('.form');
form.insertAdjacentHTML('beforeend','<div class="full card" id="skPrev" style="box-shadow:none;background:#fbfcfc"></div>');
const read=()=>({side:el('Transaction').value,ccy:el('Currency').value,face:el('Face Value').value,pricing:el('Pricing Basis').value,price:el('Price (% of nominal)').value,rate:el('Coupon Rate %').value,freq:el('Coupon Frequency').value,dayCount:el('Day-Count Basis').value,trade:el('Trade / Settlement Date').value,last:el('Last Coupon Date').value,override:el('Accrued Profit Override (optional)').value});
const refresh=()=>{
const v=read();
el('Price (% of nominal)').previousElementSibling.textContent=v.pricing==='Dirty Price'?'Dirty Price (% of nominal, accrued included)':'Clean Price (% of nominal, accrued excluded)';
const box=m.querySelector('#skPrev');
if(!(Number(v.face)&&Number(v.price)&&Number(v.rate)&&v.last&&v.trade)){box.innerHTML='<div class="muted">Enter face value, price, coupon rate, trade date and last coupon date — the clean/dirty value, accrued profit and coupon split will calculate here as you type.</div>';return}
box.innerHTML='<div class="head2"><h3>Live pricing preview</h3><span class="pill '+(v.pricing==='Dirty Price'?'pa':'pg')+'">'+v.pricing+' entry</span></div>'+skBreakdown(sukukCalc(v));
};
form.addEventListener('input',refresh);form.addEventListener('change',refresh);refresh();
}
function addSukuk(v){
const c=sukukCalc({side:v['Transaction'],ccy:v['Currency'],face:v['Face Value'],pricing:v['Pricing Basis'],price:v['Price (% of nominal)'],rate:v['Coupon Rate %'],freq:v['Coupon Frequency'],dayCount:v['Day-Count Basis'],trade:v['Trade / Settlement Date'],last:v['Last Coupon Date'],override:v['Accrued Profit Override (optional)']});
if(!c.face||!c.price){toast('Enter the face value and price to save the sukuk');return false}
if(!c.last||!c.trade){toast('Enter the trade date and last coupon date — accrued profit depends on them');return false}
const rec={isin:v['ISIN']||'—',issuer:v['Issuer']||'—',yield:v['Yield %'],maturity:v['Maturity'],custodian:v['Custodian'],calc:c};
store.sukuk.push(rec);
const table=document.querySelector('#sukuk table'),body=table.tBodies[0]||table.createTBody(),tr=document.createElement('tr');
tr.className='clk';
const dirtyIn=c.pricing==='Dirty Price';
tr.innerHTML='<td>'+skEsc(rec.isin)+' <span class="pill '+(c.buy?'pb':'pa')+'">'+(c.buy?'Buy':'Sell')+'</span></td><td>'+skEsc(rec.issuer)+'</td><td>'+c.ccy+'</td><td>'+money(c.face,c.ccy)+'</td><td>'+(+c.cleanPx.toFixed(3))+(dirtyIn?' <span class="muted">(from dirty '+(+c.dirtyPx.toFixed(3))+')</span>':'')+'</td><td>'+money(c.accrued,c.ccy)+'</td><td>'+money(c.dirty,c.ccy)+'</td><td>'+(rec.yield?skEsc(rec.yield)+'%':'—')+'</td><td>'+skEsc(rec.maturity||'—')+'</td><td><span class="pill pa">Pending</span></td>';
tr.addEventListener('click',()=>showSukukDetail(rec));
body.appendChild(tr);
updateSukukKpis();showSukukDetail(rec);
return true;
}
function showSukukDetail(rec){
const page=document.getElementById('sukuk');let d=document.getElementById('sukukDetail');
if(!d){d=document.createElement('div');d.className='card';d.id='sukukDetail';d.style.marginTop='14px';page.appendChild(d)}
d.innerHTML='<div class="head2"><h3>'+skEsc(rec.issuer)+' · '+skEsc(rec.isin)+' — '+(rec.calc.buy?'purchase':'sale')+' pricing breakdown</h3><span class="pill '+(rec.calc.pricing==='Dirty Price'?'pa':'pg')+'">'+rec.calc.pricing+' entry</span></div><p class="muted">Click any row in the register above to see its clean / dirty split and coupon profile.</p>'+skBreakdown(rec.calc);
}
function updateSukukKpis(){
const vals=document.querySelectorAll('#sukuk .grid.g3 .value');if(vals.length<3)return;
let face=0,inc=0,w=0;
store.sukuk.forEach(r=>{const c=r.calc,f=store.currencies[c.ccy]||1,s=c.buy?1:-1;face+=sc.facef;inc+=sc.annualf;w+=sc.facef(Number(r.yield)||c.rate)});
vals[0].textContent='KSh '+money(face);vals[1].textContent=face?(w/face).toFixed(2)+'%':'—';vals[2].textContent='KSh '+money(inc);
}
function openAccountingForm(kind){const map={invoice:'accountingInvoice',receipt:'accountingReceipt',bill:'accountingBill',billpayment:'accountingBillPayment',deposit:'accountingDeposit',journal:'accountingJournal'};openForm(map[kind]||'accountingJournal');}
function saveAccountingAction(type,v){
const labels={accountingInvoice:'Invoice',accountingReceipt:'Receipt',accountingBill:'Bill',accountingBillPayment:'Bill Payment',accountingDeposit:'Deposit',accountingJournal:'Journal Entry'};
const ref=v['Invoice Number']||v['Receipt Reference']||v['Bill Number']||v['Payment Reference']||v['Deposit Reference']||v['Journal Number']||nextId('accounting','ACC');
const amount=Number(v['Amount'])||0;
const desc=v['Description']||v['Narration']||v['Source']||'Accounting transaction';
let target='banking';
if(type==='accountingInvoice')target='receivables';
else if(type==='accountingBill')target='payables';
else if(type==='accountingJournal')target='journals';
const panel=document.querySelector('.acc-panel[data-panel="'+target+'"]');
const table=panel?.querySelector('table');
if(table){
const body=table.tBodies[0]||table.createTBody();
const tr=document.createElement('tr');
if(type==='accountingInvoice') tr.innerHTML=`<td>${ref}</td><td>${v['Customer / Client']}</td><td>Invoice</td><td>${v['Due Date']}</td><td>${v['Currency']}</td><td class="num">${money(amount,v['Currency'])}</td><td class="num">0</td><td class="num">${money(amount,v['Currency'])}</td><td><span class="pill pg">Open</span></td><td><button class="secondary" onclick="openAccountingForm('receipt')">Receive</button></td>`;
else if(type==='accountingBill') tr.innerHTML=`<td>${ref}</td><td>${v['Supplier']}</td><td>Bill</td><td>${v['Due Date']}</td><td>${v['Currency']}</td><td class="num">${money(amount,v['Currency'])}</td><td class="num">0</td><td class="num">${money(amount,v['Currency'])}</td><td><span class="pill pa">Due</span></td><td><button class="secondary" onclick="openAccountingForm('billpayment')">Pay</button></td>`;
else if(type==='accountingJournal') tr.innerHTML=`<td>${ref}</td><td>${v['Journal Date']}</td><td>${v['Source']}</td><td>${desc}</td><td class="num">${money(amount,v['Currency'])}</td><td class="num">${money(amount,v['Currency'])}</td><td>Finance</td><td><span class="pill pa">Pending Approval</span></td><td><button class="secondary" onclick="toast('Journal submitted for approval')">Review</button></td>`;
else { const date=v['Payment Date']||v['Deposit Date']||today(); const account=v['Deposit Account']||v['Bank / Custodian Account']||'—'; const moneyIn=(type==='accountingReceipt'||type==='accountingDeposit')?money(amount,v['Currency']):'—'; const moneyOut=type==='accountingBillPayment'?money(amount,v['Currency']):'—'; tr.innerHTML=`<td>${date}</td><td>${account}</td><td>${ref}</td><td>${desc}</td><td>${v['Currency']}</td><td class="num">${moneyIn}</td><td class="num">${moneyOut}</td><td>Accounting</td><td><span class="pill pg">For Review</span></td><td><button class="secondary" onclick="toast('Accounting transaction opened')">View</button></td>`; }
body.prepend(tr);
}
addAudit('Created '+labels[type],ref);
toast(labels[type]+' '+ref+' saved — accounting register updated');
showAcc(target);
}

function addFixedDeposit(v){
const table=document.querySelector('#fd table');if(!table)return;
const body=table.tBodies[0]||table.createTBody();
const ccy=v['Currency']||'KES';
const tr=document.createElement('tr');
tr.dataset.principal=Number(v['Principal'])||0;tr.dataset.rate=Number(v['Rate %'])||0;tr.dataset.ccy=ccy;
tr.dataset.start=v['Start Date']||today();tr.dataset.maturity=v['Maturity Date']||today();
const ref=v['Placement Reference']||nextId('fd','WD');
tr.innerHTML='<td>'+ref+'</td><td>'+(v['Bank']||'—')+'</td><td>'+(v['Custodian']||'—')+(v['Custodian Account']?' · '+v['Custodian Account']:'')+'</td><td>'+ccy+' '+money(v['Principal'])+'</td><td>'+(v['Rate %']||0)+'%</td><td>'+(v['Start Date']||'—')+'</td><td>'+(v['Maturity Date']||'—')+'</td><td class="num fdProfit">—</td><td><button class="secondary" onclick="toast('Placement '+ref+' selected')">Review</button></td>';
body.appendChild(tr);
calcFDProfit();
}
function appendRow(target,vals){let el=typeof target==='string'?document.getElementById(target):target;let table=el?.tagName==='TABLE'?el:el?.querySelector?.('table');if(!table&&typeof target==='string')table=document.querySelector('#'+target+' table');if(!table){toast('Record saved');return}let body=table.tBodies[0]||table.createTBody();const tr=document.createElement('tr');vals.forEach(x=>{const td=document.createElement('td');td.innerHTML=String(x??'—');tr.appendChild(td)});body.appendChild(tr)}
/* Central transaction engine: one input updates client funds + transaction ledger + audit + statement preview. */
function saveTransaction(v,source){
const amount=Number(v['Amount'])||0, type=v['Transaction Type']||'Receipt', ccy=v['Currency']||'KES', client=v['Client']||'Unassigned Client', portfolio=v['Portfolio']||'Unassigned Portfolio', ref=v['Reference']||nextId('txn',type.slice(0,3).toUpperCase());
const id=v.__editId||nextId('txn','TXN');
const existing=store.transactions.find(x=>x.id===id);
const rec={id,date:v['Transaction Date']||today(),client,portfolio,type,ref,ccy,amount,narration:v['Narration']||'',fx:Number(v['FX Rate to Base'])||store.currencies[ccy]||1,status:'Pending'};
if(existing){Object.assign(existing,rec);}
else {store.transactions.push(rec);}
const sign={Receipt:1,Investment:-1,Profit:1,Fee:-1,Withdrawal:-1,Transfer:0}[type]??0;
if(!existing){initial.clientFunds+=amountsign;if(type==='Receipt')initial.receipts+=amount;if(type==='Investment')initial.investments+=amount;if(type==='Profit')initial.profit+=amount;if(type==='Fee')initial.fees+=amount;if(type==='Withdrawal')initial.withdrawals+=amount;}
renderTransactionRows();updateAccountingKPIs();addAudit((existing?'Edited ':'Raised ')+type,id);toast((existing?'Transaction '+id+' updated':'Transaction '+id+' saved as Pending')+' — ledgers refreshed');
try{localStorage.setItem('salaam_demo_transactions',JSON.stringify(store.transactions))}catch(e){}
}
function renderTransactionRows(){
const body=document.querySelector('#txnTable tbody');if(body){[...store.transactions].reverse().forEach(x=>{});body.querySelectorAll('.user-txn').forEach(r=>r.remove());[...store.transactions].reverse().forEach(x=>{const tr=document.createElement('tr');tr.className='user-txn';const action='<button class="secondary" style="padding:4px 8px;margin-left:5px" onclick="editTransaction(\'' + x.id + '\')">Edit</button>';tr.innerHTML='<td>'+x.id+'</td><td>'+new Date(x.date).toLocaleDateString('en-US',{day:'2-digit',month:'short',year:'2-digit'})+'</td><td>'+x.client+'</td><td>'+x.portfolio+'</td><td>'+x.type+'</td><td>'+x.ref+' / '+x.narration+'</td><td>'+x.ccy+'</td><td class="num">'+money(x.amount,x.ccy)+'</td><td>Auto / Pending</td><td><span class="pill pa">'+x.status+'</span></td><td>User / ? '+action+'</td>';body.appendChild(tr);});}
const fb=document.querySelector('#fundsLedger tbody');if(fb){fb.querySelectorAll('.user-txn').forEach(r=>r.remove());[...store.transactions].reverse().forEach(x=>{const tr=document.createElement('tr');tr.className='user-txn';const action='<button class="secondary" style="padding:4px 8px" onclick="editTransaction(\'' + x.id + '\')">Edit</button>';const cells=[new Date(x.date).toLocaleDateString('en-US',{day:'2-digit',month:'short',year:'2-digit'}),x.client,x.portfolio,'<span class="pill '+(x.type==='Fee'?'pa':x.type==='Withdrawal'?'pr':'pg')+'">'+x.type+'</span>',x.ref,x.ccy,'?','?','?','?','?',money(initial.clientFunds)];const idx={Receipt:6,Investment:7,Profit:8,Fee:9,Withdrawal:10};if(idx[x.type]!=null)cells[idx[x.type]]=money(x.amount,x.ccy);cells.push(action);cells.forEach(c=>{const td=document.createElement('td');td.innerHTML=c;tr.appendChild(td)});fb.appendChild(tr);});}}
function editTransaction(id){const x=store.transactions.find(t=>t.id===id);if(!x)return;openForm('transaction',{...x,__editId:id});document.querySelector('#genericModal h2').textContent='Edit Transaction '+id;document.querySelector('#genericModal .primary').textContent='Save Changes';formContext='transaction';window._editingTxn=id;}
function updateAccountingKPIs(){const chips=document.querySelectorAll('#accounting .kpi-chip b');if(chips.length>=6){chips[0].textContent='KSh '+money(initial.clientFunds);chips[1].textContent='KSh '+money(initial.receipts);chips[2].textContent='KSh '+money(initial.investments);chips[3].textContent='KSh '+money(initial.profit);chips[4].textContent='KSh '+money(initial.fees);chips[5].textContent='KSh '+money(initial.withdrawals)}}
/* Generic wiring for every add/action button across the sidebar pages. */
const actionMap=[
['＋ Add Client','client'],['＋ Create Portfolio','portfolio'],['＋ New IPS','ips'],['＋ New Opportunity','opportunity'],['＋ Add Property','property'],['＋ Add Lease','lease'],['＋ Buy / Sell Sukuk','sukuk'],['＋ New Placement','fd'],['＋ New Mansa X Investment','mansa'],['＋ New Special Fund','mansa'],['＋ New Financing','financing'],['＋ New Order','order'],['＋ Record Receipt','receipt'],['＋ Submit Shariah Review','shariah'],['＋ Screen New Client','kyc'],['＋ Add Risk Rule','risk']
];
document.querySelectorAll('button').forEach(btn=>{
const label=btn.innerText.trim();const hit=actionMap.find(x=>label.includes(x[0].trim()));
if(hit)btn.addEventListener('click',e=>{e.preventDefault();openForm(hit[1])});
if(label==='＋ New Transaction'||label==='＋ Post Movement')btn.addEventListener('click',e=>{e.preventDefault();openForm('transaction')});
if(label==='＋ Record Investment')btn.addEventListener('click',e=>{e.preventDefault();openForm('transaction',{'Transaction Type':'Investment'})});
if(['Review','Investigate','Rollover','Rollover / Redeem','Generate','Preview','Run Valuation','Run Reconciliation','Apply Filters','Open Register','Open Accounting'].includes(label))btn.addEventListener('click',()=>toast(label+' completed — view refreshed'));
});
/* Filters on tables: every select/input actually filters its nearest table. */
document.querySelectorAll('.page .toolbar input, .page .toolbar select').forEach(control=>control.addEventListener('input',()=>applyFilters(control)));
document.querySelectorAll('.page .toolbar select').forEach(control=>control.addEventListener('change',()=>applyFilters(control)));
function applyFilters(control){const toolbar=control.closest('.toolbar');const table=toolbar?.parentElement?.querySelector('table')||toolbar?.nextElementSibling;if(!table)return;const controls=[...toolbar.querySelectorAll('input,select')];const trs=[...table.tBodies?.[0]?.rows||[]];trs.forEach(r=>{const ok=controls.every(c=>{const q=c.value?.toLowerCase();if(!q||q.startsWith('all ')||q==='base: kes'||q==='ytd 2026')return true;return r.innerText.toLowerCase().includes(q)});r.style.display=ok?'':'none'});}
/* Report controls create an explicit report-preview message and respect current filters. */
document.querySelectorAll('#reports .menu-cards .card button').forEach(btn=>btn.addEventListener('click',()=>{const title=btn.closest('.card')?.querySelector('h3')?.innerText||'Report';toast(title+' — generated from current controlled data')}));
/* Close overlays by clicking outside. */
window.addEventListener('click',e=>{if(e.target.classList?.contains('modal'))e.target.classList.remove('show')});
/* Persist entered transactions between refreshes where browser storage is available. */
try{const saved=JSON.parse(localStorage.getItem('salaam_demo_transactions')||'[]');if(saved.length){saved.forEach(x=>store.transactions.push(x));renderTransactionRows();}const originalSave=saveTransaction;saveTransaction=function(v,source){originalSave(v,source);try{localStorage.setItem('salaam_demo_transactions',JSON.stringify(store.transactions))}catch(e){}}}catch(e){}

/* Seamless Property + Private Financing workspace enhancement */
(function(){
const workspaces={
property:{
title:'Property lifecycle',
steps:[['Properties','Asset register & performance'],['Tenants & Leases','Occupancy and contracts'],['Documents','Property records & evidence'],['Rent Collection','Invoices, receipts & arrears'],['Expenses','Operating costs'],['Valuations','Valuation history & NAV']],
actions:{'Properties':'Add Property','Tenants & Leases':'Add Lease','Documents':'Add Document','Rent Collection':'Create Rent Invoice','Expenses':'Add Expense','Valuations':'Add Valuation'}
},
financing:{
title:'Private financing lifecycle',
steps:[['Facilities','Facility overview'],['Repayment Schedule','Scheduled instalments'],['Security','Collateral & perfection'],['Documents','Facility documentation'],['Collections','Repayments received']],
actions:{'Facilities':'New Financing','Security':'Add Security','Documents':'Add Document','Collections':'Record Collection'}
}
};
function esc(x){return String(x??'').replace(/[&<>"']/g,m=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[m]));}
function buildWorkspace(pageId){
const page=document.getElementById(pageId), cfg=workspaces[pageId]; if(!page||page.querySelector('.lifecycle-nav'))return;
const tabs=page.querySelector('.tabs'); if(!tabs)return;
const nav=document.createElement('div');nav.className='lifecycle-nav';
nav.innerHTML='<div class="lifecycle-title"><div><b>'+cfg.title+'</b><span>Select a stage below to move through the process without leaving this module.</span></div><div class="lifecycle-current" id="'+pageId+'Stage">Properties</div></div><div class="lifecycle-steps">'+cfg.steps.map((x,i)=>'<button class="lifecycle-step '+(i===0?'active':'')+'" data-step="'+esc(x[0])+'"><span>'+String(i+1).padStart(2,'0')+'</span><b>'+esc(x[0])+'</b><small>'+esc(x[1])+'</small></button>').join('<i class="lifecycle-arrow">›</i>')+'</div>';
tabs.parentNode.insertBefore(nav,tabs);
nav.querySelectorAll('.lifecycle-step').forEach(btn=>btn.addEventListener('click',()=>selectStage(pageId,btn.dataset.step)));
}
function selectStage(pageId,key){
const page=document.getElementById(pageId); if(!page)return;
const buttons=[...page.querySelectorAll('.tabs > button')]; const idx=buttons.findIndex(b=>b.innerText.trim()===key);
if(idx>=0){buttons[idx].click();}
page.querySelectorAll('.lifecycle-step').forEach(b=>b.classList.toggle('active',b.dataset.step===key));
const cur=page.querySelector('#'+pageId+'Stage');if(cur)cur.textContent=key;
showStageHint(pageId,key);
if((pageId==='property'&&key==='Rent Collection')||(pageId==='financing'&&key==='Repayment Schedule')) addWorkflowBanner(pageId,key);
}
function showStageHint(pageId,key){
const page=document.getElementById(pageId), host=page.querySelector('.context-actions');if(!host)return;
const cfg=workspaces[pageId], action=cfg.actions[key];
if(action && !host.querySelector('.stage-help')){const h=document.createElement('span');h.className='stage-help';h.textContent='Next action: '+action;host.prepend(h);}
}
function addWorkflowBanner(pageId,key){
const page=document.getElementById(pageId), table=page.querySelector('table');if(!table)return;
let b=page.querySelector('.workflow-banner');if(!b){b=document.createElement('div');b.className='workflow-banner';table.parentNode.insertBefore(b,table);}
if(pageId==='property') b.innerHTML='<b>Rent workflow:</b> Lease → Generate invoice → Record payment → Reconcile outstanding balance → Post to income/cash.';
else b.innerHTML='<b>Repayment workflow:</b> Facility terms → Generate schedule → Monitor due dates → Record collection → Update outstanding balance.';
}
function installRowSelection(pageId){
const page=document.getElementById(pageId);if(!page)return;
page.addEventListener('click',e=>{
const tr=e.target.closest('table tbody tr'); if(!tr||e.target.closest('button'))return;
page.querySelectorAll('tbody tr.selected-row').forEach(r=>r.classList.remove('selected-row'));tr.classList.add('selected-row');
const cells=[...tr.cells].map(c=>c.innerText.trim()).filter(Boolean);
let detail=page.querySelector('.selection-detail');
if(!detail){detail=document.createElement('div');detail.className='selection-detail';page.querySelector('.card')?.appendChild(detail);}
detail.innerHTML='<div><b>Selected record</b><span>Use the lifecycle stages above to continue processing this '+(pageId==='property'?'property':'facility')+'.</span></div><div class="selection-values">'+cells.slice(0,6).map((x,i)=>'<span><small>Field '+(i+1)+'</small><b>'+esc(x)+'</b></span>').join('')+'</div>';
});
}
function filterRelated(pageId,key){
const page=document.getElementById(pageId);if(!page)return;
// Keep demo data visible while making the selected lifecycle stage feel connected.
page.dataset.activeStage=key;
}
const oldRender=window.renderTabTable;
window.renderTabTable=function(page,key){oldRender(page,key);filterRelated(page.id,key);};
document.addEventListener('DOMContentLoaded',()=>{
buildWorkspace('property');buildWorkspace('financing');installRowSelection('property');installRowSelection('financing');
// Make the first stage explicit and ensure all existing tabs have click behavior.
selectStage('property','Properties');selectStage('financing','Facilities');
});
})();
</script>
<style>
.lifecycle-nav{margin:14px 0 0;padding:14px 16px;background:linear-gradient(135deg,#f7faf8,#eef5f1);border:1px solid #d9e5df;border-radius:12px}.lifecycle-title{display:flex;justify-content:space-between;align-items:center;gap:16px;margin-bottom:12px}.lifecycle-title b{font-size:14px}.lifecycle-title span{display:block;color:#718078;font-size:12px;margin-top:3px}.lifecycle-current{font-size:12px;font-weight:700;padding:7px 10px;border-radius:999px;background:#dcece4;color:#185a43}.lifecycle-steps{display:flex;align-items:stretch;gap:6px}.lifecycle-step{flex:1;text-align:left;border:1px solid #d8e3de;background:#fff;border-radius:9px;padding:9px;cursor:pointer;min-width:0}.lifecycle-step span{display:block;font-size:10px;color:#8a9790;margin-bottom:4px}.lifecycle-step b{display:block;font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.lifecycle-step small{display:block;color:#7b8781;font-size:10px;margin-top:3px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.lifecycle-step.active{border-color:#1f7a58;box-shadow:0 0 0 2px rgba(31,122,88,.10);background:#f3faf6}.lifecycle-arrow{align-self:center;color:#a1aaa5;font-size:20px}.stage-help{font-size:11px;color:#527065;margin-right:auto;padding:7px 9px;background:#f3f8f5;border-radius:7px}.workflow-banner{margin:10px 0;padding:10px 12px;border-left:3px solid #28795b;background:#f5faf7;color:#52665d;font-size:12px;border-radius:6px}.selected-row{outline:2px solid rgba(31,122,88,.18);background:#f7fbf9!important}.selection-detail{margin-top:12px;padding:12px;border-top:1px solid #e3ebe7;background:#fbfcfc;border-radius:8px}.selection-detail>div:first-child b{display:block;font-size:12px}.selection-detail>div:first-child span{display:block;color:#7a8781;font-size:11px;margin-top:2px}.selection-values{display:grid;grid-template-columns:repeat(6,1fr);gap:8px;margin-top:10px}.selection-values span{padding:7px 8px;background:#fff;border:1px solid #e3ebe7;border-radius:6px;min-width:0}.selection-values small{display:block;color:#8b9691;font-size:9px}.selection-values b{display:block;font-size:11px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}@media(max-width:900px){.lifecycle-steps{overflow:auto}.lifecycle-step{min-width:130px}.selection-values{grid-template-columns:repeat(2,1fr)}}
.section-tab-info{display:flex;align-items:center;gap:10px;margin:10px 0;padding:10px 12px;background:#f7faf8;border:1px solid #dfe9e4;border-radius:8px}.section-tab-info b{font-size:12px;color:#1d5e47}.section-tab-info span{font-size:11px;color:#718078}.tabs button:focus-visible{outline:2px solid #1f7a58;outline-offset:2px}
.tabs button{user-select:none}.tabs button:hover{color:var(--gold);background:#fafbf9}.tabs[role="tablist"] button{min-height:38px}
</style>
<style>
.accounting-home-grid{display:grid;grid-template-columns:1.55fr 1fr;gap:14px}.accounting-workspace-card{background:#fff;border:1px solid var(--line);border-radius:10px;padding:16px;box-shadow:var(--shadow)}.ahc-title{display:flex;justify-content:space-between;align-items:center;gap:10px;margin-bottom:12px}.ahc-title h3{margin:3px 0 0;font-size:14px}.ahc-kicker{font-size:9px;letter-spacing:1px;color:#789088;font-weight:800}.quick-action-grid{display:grid;grid-template-columns:repeat(3,1fr);gap:9px}.quick-action{border:1px solid #dfe7e3;background:#fbfcfc;border-radius:9px;padding:12px;text-align:left;cursor:pointer;min-height:82px}.quick-action:hover{border-color:#b9d3c8;background:#f4faf7;transform:translateY(-1px)}.quick-action span{display:inline-flex;width:22px;height:22px;border-radius:50%;align-items:center;justify-content:center;background:#e0eee8;color:#1c6b50;font-weight:800;margin-bottom:5px}.quick-action b{display:block;font-size:11px}.quick-action small{display:block;color:#7a8881;font-size:9px;margin-top:3px}.accounting-bars{display:flex;align-items:end;justify-content:space-around;height:150px;border-bottom:1px solid var(--line);gap:20px;padding:10px 20px 0}.accounting-bars>div{height:100%;display:flex;flex-direction:column;justify-content:end;align-items:center;gap:3px;flex:1}.accounting-bars i{display:block;width:36px;background:#3e897c;border-radius:5px 5px 0 0}.accounting-bars span{font-size:9px;color:var(--muted)}.accounting-bars b{font-size:10px}@media(max-width:900px){.accounting-home-grid{grid-template-columns:1fr}.quick-action-grid{grid-template-columns:repeat(2,1fr)}}
</style>
<style>
.flowsteps{margin:0 0 14px}.fslab{font-size:11px;color:var(--muted);margin-bottom:6px}.fsrow{display:flex;gap:6px;overflow:auto}.fs{flex:1;min-width:118px;text-align:left;border:1px solid var(--line);background:#fff;border-radius:9px;padding:8px 9px;cursor:pointer}.fs i{font-style:normal;display:inline-flex;width:18px;height:18px;border-radius:50%;background:#dfe6e9;color:#5d6973;font-size:10px;font-weight:800;align-items:center;justify-content:center;margin-right:5px}.fs b{font-size:11px}.fs small{display:block;color:var(--muted);font-size:9.5px;margin-top:2px}.fs.done i{background:var(--green);color:#fff}.fs.cur{border-color:var(--gold);box-shadow:0 0 0 2px rgba(183,131,53,.15)}.fs.cur i{background:var(--gold);color:#fff}.fs.here{background:#f3faf6;border-color:var(--nav3)}
.fdinputs{display:grid;grid-template-columns:repeat(5,1fr);gap:9px;margin:12px 0}.fdinputs label{display:block;color:var(--muted);font-size:9.5px;font-weight:750;margin-bottom:3px}.fdinputs input,.fdinputs select{width:100%;border:1px solid var(--line);border-radius:7px;padding:7px;background:#fff}
.seg{display:inline-flex;border:1px solid var(--line);border-radius:8px;overflow:hidden}.seg button{border:0;background:#fff;padding:8px 12px;cursor:pointer;font-weight:700;font-size:11px}.seg button.on{background:var(--nav2);color:#fff}
.wfr{display:grid;grid-template-columns:260px 1fr 130px;gap:10px;align-items:center;margin:7px 0;font-size:11px}.wfr small{display:block;color:var(--muted);font-size:9.5px}.wfb{height:14px;background:#edf1f2;border-radius:4px}.wfb i{display:block;height:100%;border-radius:4px}
tr.clk{cursor:pointer}tr.sel{background:#f3faf6!important;outline:2px solid rgba(23,129,90,.25)}.barset .baritem b{display:block;color:var(--ink);font-size:9px}
@media(max-width:1200px){.fdinputs{grid-template-columns:repeat(3,1fr)}.wfr{grid-template-columns:150px 1fr 100px}}
</style>
<script>
(function(){
const $=(s,r=document)=>r.querySelector(s),$$=(s,r=document)=>[...r.querySelectorAll(s)];
const fm=n=>(+n||0).toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:2}),r2=x=>Math.round((x+(x<0?-1:1)*1e-9)*100)/100;
const MN=['Jan','Feb','Mar','Apr','May','Jun','Jul','Aug','Sep','Oct','Nov','Dec'];
const D=s=>new Date(s+'T00:00:00Z'),ISO=d=>d.toISOString().slice(0,10),dt=s=>{const d=D(s);return d.getUTCDate()+' '+MN[d.getUTCMonth()]+' '+d.getUTCFullYear()};
const F={client:'Rayaan',bank:'Counterparty Bank A',cust:'Absa Custody',ccy:'USD',P:1000000,rate:4.25,start:'2026-01-01',mat:'2026-08-12',wht:15,cf:0.1,vat:16,exc:20,share:80,incl:false,asOf:'2026-07-31',view:1,sel:0,post:{0:'posted',1:'pending'},rcv:{},wp:{},fp:{},tr:{},oth:[],matured:false,ord:'ORD-0001'};
const fx=()=>store.currencies.USD,K=x=>F.ccy==='USD'?xfx():x,M=x=>F.ccy+' '+fm(x),KS=x=>'KSh '+fm(K(x)),basis=c=>c==='USD'?360:365;
const P=(c,t)=>`<span class="pill p${c}">${t}</span>`,sum=(a,k)=>r2(a.reduce((t,r)=>t+r[k],0));
const acc=()=>({1000:['Custody Account — '+F.cust+' ('+F.ccy+')','Asset'],1250:['Wakala Fixed Deposit — '+F.bank,'Asset'],1300:['Accrued Income (Wakala profit receivable)','Asset'],2100:['Client Trust Funds — '+F.client,'Liability'],2200:['Custody Fee Payable','Liability'],2210:['VAT on Custody Fee Payable','Liability'],2220:['Excise Duty on Custody Fee Payable','Liability'],2230:['Final Withholding Tax Payable — KRA','Liability'],1010:['Cash — SIBK Office Account','Asset'],4400:['Fixed Deposit Management Fee Income','Income']});
const CU={'BOA Custody':{KES:1110,USD:1120},'Absa Custody':{KES:1130,USD:1140}};
const NC=k=>k===1000?((CU[F.cust]||{})[F.ccy]||1140):k===1250?(/boa/i.test(F.bank)?1210:1220):({1010:1190,1300:1310,2100:2110,2200:2330,2210:2340,2220:2350,2230:2360,4400:4810})[k]||k;
const GL=(a,b)=>NC(a)+' → '+b.map(NC).join('/');
const AN=c=>NC(c)+' '+acc()[c][0];
function coaF(){const q=($('#coaQ').value||'').toLowerCase(),t=$('#coaT').value;$$('#coaTable tbody tr').forEach(r=>r.style.display=(!t||r.dataset.t===t)&&(!q||r.textContent.toLowerCase().includes(q))?'':'none')}
const jeId=r=>'JE-'+r.a.slice(2,4)+r.a.slice(5,7);
function sched(){const b=basis(F.ccy),s=D(F.start),m=D(F.mat),out=[];let y=s.getUTCFullYear(),mo=s.getUTCMonth();
for(let i=0;i<60;i++,mo++){const ms=new Date(Date.UTC(y,mo,1)),me=new Date(Date.UTC(y,mo+1,0)),a=ms<s?s:ms,e=me>m?m:me;if(a>m)break;
out.push({i,lab:MN[ms.getUTCMonth()]+' '+ms.getUTCFullYear(),a:ISO(a),e:ISO(e),days:Math.round((e-a)/864e5)+(F.incl?1:0),due:ISO(e)<=F.asOf,st:F.post[i]})}
const td=out.reduce((t,r)=>t+r.days,0);let run=0;
out.forEach((r,k)=>{r.g=k<out.length-1?r2(F.PF.rate/100r.days/b):r2(r2(F.PF.rate/100td/b)-run);run=r2(run+r.g);r.cum=run;
r.w=r2(r.gF.wht/100);r.w2=r2(r.gF.wht/100);r.c=r2(F.PF.cf/100/12);r.v=r2(r.cF.vat/100);r.x=r2(r.cF.exc/100);r.ex=r2(r.w+r.w2+r.c+r.v+r.x);r.n=r2(r.g-r.ex);r.cl=r2(r.nF.share/100);r.f=r2(r.n-r.cl)});
return out}
const pairs=r=>[[1300,2100,r.g,'Gross profit accrued — '+r.days+' days × '+F.rate+'% ÷ '+basis(F.ccy)],[2100,1300,r.w,'Withholding tax at source @ '+F.wht+'% of gross profit'],[2100,2230,r.w2,'Final withholding tax @ '+F.wht+'% of gross profit'],[2100,2200,r.c,'Custody fee '+F.cf+'% ÷ 12 on principal'],[2100,2210,r.v,'VAT @ '+F.vat+'% on custody fee'],[2100,2220,r.x,'Excise duty @ '+F.exc+'% on custody fee'],[2100,4400,r.f,'SIBK profit-share @ '+(100-F.share)+'% of net distributable']];
function RC(S){return r2(S.reduce((t,x)=>t+(F.rcv[x.i]?x.g-x.w:0),0))}
function TR(S){return r2(S.reduce((t,x)=>t+(F.tr[x.i]?x.f:0),0))}
function remPairs(){const v=r2(sched().reduce((t,r)=>t+(r.st==='posted'&&!F.rcv[r.i]?r.g-r.w:0),0));return v?[[1000,1300,v,'Remaining net profit received at maturity']]:[]}
function cashJ(jn,r){const id=jeId(r).slice(3),u=F.cust,P1=(k,t,pr)=>jn(k+'-'+id,r.e,'Custody',t+' — '+r.lab,pr,'posted',r.i);
if(F.rcv[r.i])P1('RC','Profit received into '+u,[[1000,1300,r2(r.g-r.w),'Net profit credited by '+F.bank+' (gross − WHT at source)']]);
if(F.wp[r.i])P1('WT','Final WHT remitted to KRA',[[2230,1000,r.w2,'Final WHT paid to KRA from '+u+' cash']]);
if(F.fp[r.i])P1('CP','Custody fee, VAT & excise paid to '+u,[[2200,1000,r.c,'Custody fee'],[2210,1000,r.v,'VAT on custody fee'],[2220,1000,r.x,'Excise duty on custody fee']]);
if(F.tr[r.i])P1('ST','SIBK profit-share moved to office account',[[1010,1000,r.f,'Transfer from '+u+' to SIBK office account']])}
function journals(S){const J=[],jn=(id,date,src,narr,pr,st,mo)=>J.push({id,date,src,narr,pairs:pr,st,mo,amt:r2(pr.reduce((t,p)=>t+p[2],0))});
jn('JE-0001',F.start,'Client Funds','Client money received — '+F.client,[[1000,2100,F.P,'Receipt into '+F.cust+' custody account']],'posted');
jn('JE-0002',F.start,'Investment','Order '+F.ord+' executed — Wakala placement with '+F.bank,[[1250,1000,F.P,'Principal placed']],'posted');
S.forEach(r=>{if(r.st){jn(jeId(r),r.e,'Investment','Month-end profit, expenses & sharing — '+r.lab,pairs(r),r.st,r.i);if(r.st==='posted')cashJ(jn,r)}});F.oth.forEach((o,k)=>jn('JO-'+String(k+1).padStart(3,'0'),o.e,'Custody',o.desc,[[2100,1000,o.amt,'Client money paid out of custody cash']],'posted'));
if(F.matured)jn('JE-MAT',F.mat,'Investment','Maturity settlement — '+F.bank,[[1000,1250,F.P,'Principal returned']].concat(remPairs()),'posted');
return J}
function bal(J){const b={};J.filter(j=>j.st==='posted').forEach(j=>j.pairs.forEach(p=>{b[p[0]]=(b[p[0]]||0)+p[2];b[p[1]]=(b[p[1]]||0)-p[2]}));Object.keys(acc()).forEach(k=>b[k]=r2(b[k]||0));return b}
function lines(S){const L=[{d:F.start,t:'Receipt',ref:'JE-0001',n:'Client money received',rc:F.P,st:'posted'},{d:F.start,t:'Investment',ref:F.ord,n:'Wakala placement — '+F.bank,inv:F.P,st:'posted'}];
S.forEach(r=>{if(!r.st)return;const s=r.st,ref=jeId(r);L.push({d:r.e,t:'Profit',ref,n:'Gross profit '+r.lab+' ('+r.days+' days)',pr:r.g,st:s},{d:r.e,t:'Fee',ref,n:'Withholding tax at source + final ('+F.wht+'% × 2) — '+r.lab,fee:r2(r.w+r.w2),st:s},{d:r.e,t:'Fee',ref,n:'Custody fee + VAT + excise — '+r.lab,fee:r2(r.c+r.v+r.x),st:s},{d:r.e,t:'Fee',ref,n:'SIBK profit-share — '+r.lab,fee:r.f,st:s})});
F.oth.forEach(o=>L.push({d:o.e,t:'Withdrawal',ref:'JO',n:o.desc,wd:o.amt,st:'posted'}));let c=0;L.forEach(l=>{if(l.st==='posted')c+=(l.rc||0)-(l.inv||0)+(l.pr||0)-(l.fee||0)-(l.wd||0);l.cl=r2(c)});return L}
function fill(t,rows){if(!t)return;const b=t.tBodies[0]||t.createTBody();$$('.flow-row',b).forEach(r=>r.remove());const fr=document.createDocumentFragment();
rows.forEach(r=>{const tr=document.createElement('tr');tr.className='flow-row';tr.innerHTML=r.map(c=>{c=String(c);return c[0]==='#'?'<td class="num">'+c.slice(1)+'</td>':'<td>'+c+'</td>'}).join('');fr.appendChild(tr)});b.prepend(fr)}
function aud(action,ref,mod,user){const b=$('#auditBody');if(!b)return;const tr=document.createElement('tr');tr.innerHTML=`<td>${new Date().toLocaleTimeString('en-GB',{hour:'2-digit',minute:'2-digit'})}</td><td>${user||'User'}</td><td>${mod||'Fixed Deposits'}</td><td>${action}</td><td>${ref}</td><td>Rayaan Wakala flow</td>`;b.prepend(tr)}
const pn=k=>$('.acc-panel[data-panel="'+k+'"]'),tb=k=>$('table',pn(k)),pill=(s)=>s==='posted'?P('g','Posted'):P('a','Pending Approval');
const actBtn=r=>r.st==='posted'?P('g','Posted'):r.st==='pending'?`<button class="primary" data-act="approve" data-i="${r.i}">Approve</button>`:r.due?`<button class="secondary" data-act="post" data-i="${r.i}">Post month</button>`:P('c','Projected · ends '+dt(r.e));
/* ---------- lifecycle stepper ---------- */
const STEPS=[['Order executed','Funds released to bank','orders'],['Placement confirmed','Bank confirmation','fd',1],['Monthly gross profit','Days × rate ÷ 360 / 365','fd',1],['Expenses','WHT, custody, VAT, excise','fd',2],['Profit sharing','Client vs SIBK','fd',3],['Accounting','Journals & approval','accounting'],['Custody cash','Profit in, fees out, transfers','custody'],['Maturity','Redeem / rollover','maturity']];
function renderSteps(S){const any=S.some(r=>r.st),all=S.every(r=>r.st==='posted'),st=[true,true,true,any,any,all,F.matured,F.matured],cur=st.indexOf(false);
$$('.flowsteps').forEach(h=>{const pg=h.dataset.here;h.innerHTML=`<div class="fslab">${F.client} · ${F.ccy} ${fm(F.P)} Wakala fixed deposit — follow the flow, or click a stage to open it</div><div class="fsrow">`+STEPS.map((s,i)=>`<button class="fs ${st[i]?'done':''} ${i===cur?'cur':''} ${s[2]===pg&&(pg!=='fd'||(i>1&&s[3]===F.view))?'here':''}" data-act="step" data-i="${i}"><i>${st[i]?'✓':i+1}</i><b>${s[0]}</b><small>${s[1]}</small></button>`).join('')+'</div>'})}
/* ---------- actions ---------- */
function postMonth(i){const S=sched(),r=S[i];if(!r.due)return toast('Month ends '+dt(r.e)+' — move the as-of date past it to post');F.post[i]='pending';aud('Month-end batch posted for approval — '+r.lab,jeId(r),'Accounting','Fund Accountant');toast(r.lab+' batch created — awaiting checker approval');renderAll()}
function approveMonth(i){const r=sched()[i];F.post[i]='posted';aud('Batch approved & posted to GL — '+r.lab,jeId(r),'Approvals','Head of Operations');toast(r.lab+' approved — ledgers, statements and reports updated');renderAll()}
function processMaturity(){const S=sched();if(F.asOf<F.mat)return toast('Maturity is '+dt(F.mat)+' — set the as-of date to '+dt(F.mat)+' or later');if(!S.every(r=>r.st==='posted'))return toast('Post and approve every month-end batch before settling maturity');F.matured=true;aud('Maturity processed — principal + net profit received',F.ord,'Maturity','Treasury');toast('Maturity settled — cash received in '+F.cust);renderAll()}
function showJ(j){const rows=j.pairs.map((p,k)=>`<tr><td>${j.id}-${k+1}</td><td>${AN(p[0])}</td><td>${AN(p[1])}</td><td class="num">${fm(p[2])}</td><td>${p[3]}</td></tr>`).join('');
openFlow('Journal '+j.id,j.narr+' · '+dt(j.date)+' · '+(j.st==='posted'?'Posted':j.st==='pending'?'Pending approval':'Preview — not yet posted'),`<table><thead><tr><th>Line</th><th>Debit</th><th>Credit</th><th class="num">${F.ccy}</th><th>Basis</th></tr></thead><tbody>${rows}</tbody><tfoot><tr><td colspan="3"><b>Total debits = total credits</b></td><td class="num"><b>${fm(j.amt)}</b></td><td></td></tr></tfoot></table>`,j.st==='pending'?`<button class="primary" data-act="approve" data-i="${j.mo}">Approve &amp; post</button>`:'')}
function openFlow(t,sub,html,extra){$('#flowModal .modalbox').innerHTML=`<button class="secondary" style="float:right" onclick="document.getElementById('flowModal').classList.remove('show')">Close</button><h2>${t}</h2><div class="sub">${sub}</div>${html}<div class="modal-actions">${extra||''}</div>`;$('#flowModal').classList.add('show')}
function allocation(){const S=sched().filter(r=>r.st==='posted');openFlow('Client Profit Allocation — '+F.client,'Posted months only · '+F.client+' '+F.share+'% / SIBK '+(100-F.share)+'% of net distributable profit',S.length?`<table id="allocTbl"><thead><tr><th>Month</th><th class="num">Gross</th><th class="num">WHT (source + final)</th><th class="num">Custody + VAT + excise</th><th class="num">Net</th><th class="num">Client</th><th class="num">SIBK</th><th>Audit ref</th></tr></thead><tbody>${S.map(r=>`<tr><td>${r.lab}</td><td class="num">${fm(r.g)}</td><td class="num">${fm(r.w+r.w2)}</td><td class="num">${fm(r.c+r.v+r.x)}</td><td class="num">${fm(r.n)}</td><td class="num">${fm(r.cl)}</td><td class="num">${fm(r.f)}</td><td>${jeId(r)}</td></tr>`).join('')}</tbody><tfoot><tr><td><b>Total</b></td><td class="num"><b>${fm(sum(S,'g'))}</b></td><td class="num"><b>${fm(sum(S,'w')+sum(S,'w2'))}</b></td><td class="num"><b>${fm(sum(S,'c')+sum(S,'v')+sum(S,'x'))}</b></td><td class="num"><b>${fm(sum(S,'n'))}</b></td><td class="num"><b>${fm(sum(S,'cl'))}</b></td><td class="num"><b>${fm(sum(S,'f'))}</b></td><td></td></tr></tfoot></table>`:'<div class="empty">No approved months yet — approve a month-end batch first.</div>',`<button class="secondary" onclick="exportTable('allocTbl','client-profit-allocation.csv')">Excel</button>`)}
/* ---------- init DOM ---------- */
function init(){
const fd=$('#fd');$('#fd .toolbar+table').id='fdRegister';
const flow=document.createElement('div');flow.className='card';flow.style.marginTop='14px';flow.id='fdFlow';
const INP=[['client','Client','text'],['bank','Placement bank','text'],['cust','Custodian','select','Absa Custody|BOA Custody|NCBA|KCB|Co-operative Bank'],['ccy','Currency (USD ÷360 · KES ÷365)','select','USD|KES'],['P','Principal','number'],['rate','Profit rate % p.a.','number'],['start','Start date','date'],['mat','Maturity date','date'],['wht','WHT % on gross profit (charged at source and again as final)','number'],['cf','Custody fee % p.a. (÷12)','number'],['vat','VAT % on custody fee','number'],['exc','Excise % on custody fee','number'],['share','Client share % of net','number'],['incl','Day count','select','End − Start (as specified)|Inclusive (End − Start + 1)'],['asOf','As-of date','date']];
flow.innerHTML=`<div class="flowsteps" data-here="fd"></div><div class="head2"><h3>Placement workbench — inputs drive every tab</h3><span class="muted">Editing an input recalculates the schedule and resets month postings</span></div><div class="fdinputs" id="fdInputs">${INP.map(f=>`<div><label>${f[1]}</label>${f[2]==='select'?`<select data-k="${f[0]}">${f[3].split('|').map(o=>`<option>${o}</option>`).join('')}</select>`:`<input data-k="${f[0]}" type="${f[2]}" ${f[2]==='number'?'step="any"':''}>`}</div>`).join('')}</div><div class="formula" id="fdFormula"></div><div class="toolbar" style="margin-top:12px"><div class="seg" id="fdSeg"><button data-view="1">1 · Gross profit</button><button data-view="2">2 · Less expenses</button><button data-view="3">3 · Profit sharing</button></div><div class="spacer"></div><button class="secondary" data-act="asmat">As-of → maturity</button><button class="secondary" data-act="postall">Post all due months</button><button class="secondary" data-act="apprall">Approve all (checker)</button><button class="secondary" data-act="resetp">Reset postings</button><button class="secondary" onclick="exportTable('fdSched','wakala-profit-schedule.csv')">Excel</button></div><div style="overflow:auto"><table id="fdSched"></table></div><div id="fdBreak" style="margin-top:14px"></div>`;
$('#fd .grid.g4').after(flow);
$$('#fdInputs [data-k]').forEach(el=>{const k=el.dataset.k;el.value=k==='incl'?(F.incl?'Inclusive (End − Start + 1)':'End − Start (as specified)'):F[k]});
$('#fdInputs').addEventListener('input',e=>{const t=e.target,k=t.dataset.k;if(!k)return;let v=t.value;if(['P','rate','wht','cf','vat','exc','share'].includes(k))v=parseFloat(v)||0;if(k==='incl')v=v.startsWith('Incl');F[k]=v;if(k!=='asOf'){F.post={};F.rcv={};F.wp={};F.fp={};F.tr={};F.oth=[];F.matured=false;F.sel=0}renderAll()});
$('#fdSeg').addEventListener('click',e=>{const b=e.target.closest('[data-view]');if(b){F.view=+b.dataset.view;renderAll()}});
$('#fdSched').addEventListener('click',e=>{const tr=e.target.closest('tr[data-i]');if(tr&&!e.target.closest('button')){F.sel=+tr.dataset.i;renderAll()}});
const hd=(id,pg)=>{const p=document.getElementById(pg),h=document.createElement('div');h.className='flowsteps';h.dataset.here=pg;$('.head',p).after(h)};['dashboard','orders','cash','accounting','custody','maturity','approvals'].forEach(p=>hd(0,p));
const t=document.createElement('div');t.className='card';t.id='ordTicket';t.style.marginBottom='14px';$('#orders .flowsteps').after(t);const cw=document.createElement('div');cw.className='card';cw.id='custWB';cw.style.marginBottom='14px';$('#custody .flowsteps').after(cw);cw.addEventListener('change',e=>{if(e.target.id==='cwSel'){F.sel=+e.target.value;renderAll()}});const co=document.createElement('div');co.id='custOld';cw.after(co);co.append($('#custody .stat-grid'),$('#custody > .card:not(#custWB)'));$('#accounting').addEventListener('input',e=>{if(e.target.id==='coaQ')coaF()});$('#accounting').addEventListener('change',e=>{if(e.target.id==='coaT')coaF();const t=e.target;if(t.classList.contains('fsSel'))F.asof=+t.value;else if(t.id==='fsMode')F.fsMode=t.value;else if(t.id==='fsKes')F.fsKes=t.checked;else if(t.id==='fsFx')F.fx=+t.value||129;else return;renderAll()});
const m=document.createElement('div');m.id='flowModal';m.className='modal';m.innerHTML='<div class="modalbox"></div>';document.body.appendChild(m);
const am=document.createElement('div');am.className='accounting-workspace-card';am.id='accMonth';am.style.marginTop='14px';pn('home').appendChild(am);
am.addEventListener('change',e=>{if(e.target.id==='accMonthSel'){F.sel=+e.target.value;renderAll()}});
$('#pipeline .grid.g3').insertAdjacentHTML('beforeend','<div class="card" id="pipeDone"><h3>Executed — Monitoring</h3></div>');
$('#admin .grid.g3').insertAdjacentHTML('beforeend','<div class="card" id="admParams"></div>');
$('#statementClient').innerHTML='<option>All Clients</option><option>'+F.client+'</option>';
[['Client Profit Allocation',allocation],['Profitability',allocation]].forEach(([h,f])=>$$('#reports .menu-cards .card').filter(c=>$('h3',c).textContent===h).forEach(c=>$('button',c).addEventListener('click',f)));
[['Fund Accountant','Opening client money booked — JE-0001','Accounting'],['Dealer','Order ORD-0001 captured — Wakala placement','Orders'],['Head of Investments','Order ORD-0001 approved (checker)','Orders'],['Dealer','Order ORD-0001 executed — funds released to placement bank','Orders'],['Fixed Deposits','Placement confirmation received from bank','Fixed Deposits']].forEach(a=>aud(a[1],F.ord,a[2],a[0]));
document.addEventListener('click',e=>{const b=e.target.closest('[data-act]');if(!b)return;const a=b.dataset.act,i=+b.dataset.i,S=sched();
if(a==='post')postMonth(i);else if(a==='approve'){approveMonth(i);$('#flowModal').classList.remove('show')}else if(a==='step'){const s=STEPS[i];if(s[3])F.view=s[3];go(s[2]);renderAll()}
else if(a==='jv'){const j=journals(S).find(x=>x.id===b.dataset.id);if(j)showJ(j)}else if(a==='prev'){const r=S[i];showJ({id:jeId(r),date:r.e,narr:'Month-end journal preview — '+r.lab,pairs:pairs(r),st:r.st||'draft',mo:i,amt:r2(pairs(r).reduce((t,p)=>t+p[2],0))})}
else if(a==='asmat'){F.asOf=F.mat;$('[data-k=asOf]').value=F.asOf;renderAll();toast('As-of date set to maturity')}
else if(a==='postall'){let n=0;S.forEach(r=>{if(r.due&&!r.st){F.post[r.i]='pending';n++}});aud('Bulk month-end posting ('+n+' months)',F.ord,'Accounting','Fund Accountant');toast(n+' month-end batches sent for approval');renderAll()}
else if(a==='apprall'){let n=0;S.forEach(r=>{if(r.st==='pending'){F.post[r.i]='posted';n++}});aud('Bulk approval ('+n+' batches)',F.ord,'Approvals','Head of Operations');toast(n+' batches approved');renderAll()}
else if(a==='resetp'){F.post={};F.rcv={};F.wp={};F.fp={};F.tr={};F.oth=[];F.matured=false;renderAll();toast('Postings reset')}
else if(a==='mat')processMaturity();else if(a==='roll')toast('Rollover instruction captured — new placement workflow opened');else if(a==='go')go(b.dataset.p);else if(a.startsWith('c_'))custAct(a);else if(a==='fsd'){F.drill=b.dataset.k;renderAll()}});
window.calcFDProfit=calcFD;window.updateAccountingKPIs=()=>renderAll();
const prev=window.renderTabTable;window.renderTabTable=function(pg,key){prev(pg,key);const R=tabRows(pg.id,key);if(R)fill($('table',pg),R)};
}
function tabRows(id,key){const S=sched(),J=journals(S),B=bal(J),acr=sum(S.filter(r=>r.st==='posted'),'g'),net=r2(S.filter(r=>r.st==='posted').reduce((t,r)=>t+r.g-r.w,0)),c=F.ccy,cl=F.client;const led=M(-B[2100]);
const m={custody:{'All Reconciliations':[[F.cust+' cash',M(B[1000]),M(B[1000]),'0.00','Custody Ops',P('g','Matched')],['Wakala FD principal',M(B[1250]),M(F.matured?0:F.P),'0.00','Investments',P('g','Matched')],['Accrued profit receivable',M(B[1300]),M(0),M(B[1300]),'Treasury',B[1300]?P('a','Timing'):P('g','Matched')]],'Client Funds':[[cl,cl+' Wakala Portfolio',led,led,'0.00',P('g','Matched')]],'Custodian Cash':[[F.cust,c+' Client Account',M(B[1000]),M(B[1000]),'0.00',P('g','Matched')]],'Securities':[['Wakala FD — '+F.bank,'Placement (no ISIN)',F.matured?0:1,F.matured?0:1,'0',P('g','Matched')]],'Income / Profit':[['Wakala profit — '+cl,M(sum(S,'g')-sum(S,'w')),M(net),M(F.matured?net:0),M(F.matured?0:net),F.matured?P('g','Received'):P('a','Accruing')]]},
risk:{'Risk Register':[[cl+' Wakala Portfolio','Counterparty','Single bank ≤ 100% of Wakala sleeve','100%','100%','0%',P('g','Within limit')],[cl+' Wakala Portfolio','Credit','Placement bank rated ≥ A−','Pass','Pass','—',P('g','Compliant')]],'Internal Limits':[[cl+' Wakala Portfolio','Custodian concentration','100%','100%','0%',P('g','Within limit')]]},
shariah:{'Client Screening':[[cl,'Private Wealth',P('g','Complete'),'Clear','Medium','Compliance Officer',P('g','Approved'),'Review']],'KYC Approval Queue':[[cl,'KYC-0001','Complete','Compliance Officer','Approved','Head of Compliance','01 Dec 2025']],'AML / Sanctions':[[cl,'Sanctions + PEP','Clear','01 Dec 2025','Compliance Officer',P('g','Closed')]]}};
return (m[id]||{})[key]}
/* ---------- calcFD override: End − Start rule, ÷360 USD / ÷365 KES ----------  */
function calcFD(){const S=sched(),sel=$('#fdPeriod');if(!sel||!S.length)return;const v=sel.value,idx=S.findIndex(r=>r.a.slice(0,7)===v);if(idx>=0&&idx!==F.sel){F.sel=idx;renderAll();return}
const [y,m]=v.split('-').map(Number),ms=new Date(Date.UTC(y,m-1,1)),me=new Date(Date.UTC(y,m,0));let tot=0;
const g=(p,rt,cc,st,mt)=>{const s=D(st),t=D(mt),a=s>ms?s:ms,e=t<me?t:me;return a>e?0:r2(prt/100(Math.round((e-a)/864e5)+(F.incl?1:0))/basis(cc))};
$$('#fdRegister tr[data-principal]').forEach(tr=>{const cc=tr.dataset.ccy,p=g(+tr.dataset.principal,+tr.dataset.rate,cc,tr.dataset.start,tr.dataset.maturity);tr.querySelector('.fdProfit').textContent=p?cc+' '+fm(p):'— (not held this period)';tot+=p(cc==='KES'?1:(store.currencies[cc]||1))});
const r=S[Math.max(0,idx)];if(r){$('#fdRegister .flow-row .fdProfit').textContent=M(r.g);tot+=K(r.g)}
$('#fdMonthlyOut').textContent='KSh '+fm(tot);$('#fdPeriodLabel').textContent=ms.toLocaleString('en-GB',{month:'long',year:'numeric',timeZone:'UTC'})+' · '+F.ccy+' ÷ '+basis(F.ccy)}
/* ---------- custody cash account: monthly routine ---------- */
const cb=()=>bal(journals(sched()))[1000];
function doStep(key,k){const r=sched()[k];if(r.st!=='posted')return 'Approve the '+r.lab+' month-end accrual first';
const m={rcv:[0,'Profit received into custody'],wp:[r.w2,'Final WHT paid to KRA'],fp:[r2(r.c+r.v+r.x),'Custody fee, VAT & excise paid'],tr:[r.f,'SIBK profit-share transferred']}[key];
if(F[key][k])return 'Already done for '+r.lab;
if(key!=='rcv'&&cb()<m[0]-.004)return 'Insufficient custody cash: '+M(cb())+' available, '+M(m[0])+' needed. Receive the profit first.';
F[key][k]=1;aud(m[1]+' — '+r.lab,jeId(r),'Custody','Fund Accountant');return ''}
function custAct(a){const k=F.sel;let r=sched()[k],e='',ok='Done';const steps=['rcv','wp','fp','tr'],key=a.slice(2);
const month=q=>{if(sched()[q].st!=='posted'&&sched()[q].due)F.post[q]='posted';for(const s of steps){const x=doStep(s,q);if(x&&!/^Already/.test(x))return x}return ''};
if(a==='c_post'){if(!r.due)e='Month ends '+dt(r.e)+' — move the as-of date past it';else F.post[k]='posted'}
else if(steps.includes(key))e=doStep(key,k);
else if(a==='c_run'){if(!r.due)e='Month ends '+dt(r.e)+' — move the as-of date past it';else{e=month(k);ok='Monthly routine completed for '+r.lab}}
else if(a==='c_all'){for(const q of sched().filter(x=>x.due).map(x=>x.i)){e=month(q);if(e)break}ok='All due months processed'}
else if(a==='c_oth'){const amt=r2(+$('#cwAmt').value||0);if(amt<=0)e='Enter an amount';else if(cb()<amt)e='Insufficient custody cash: '+M(cb())+' available';else{F.oth.push({e:r.e,amt,desc:$('#cwDesc').value||'Client withdrawal'});aud('Other custody payment — '+amt,'JO-'+F.oth.length,'Custody','Fund Accountant');ok='Payment made from custody cash'}}
if(e)toast(e);else toast(ok);renderAll()}
function renderCust(S,J,B){const k=Math.min(F.sel,S.length-1),r=S[k],c=F.ccy;
const cl=i=>{let t=0;for(let q=0;q<=i;q++){const x=S[q];if(F.rcv[q])t+=x.g-x.w;if(F.wp[q])t-=x.w2;if(F.fp[q])t-=x.c+x.v+x.x;if(F.tr[q])t-=x.f}F.oth.forEach(o=>{if(S.findIndex(y=>y.e===o.e)<=i)t-=o.amt});return r2(t)},op=k?cl(k-1):0;
const due=r2(S.reduce((t,x)=>t+(F.rcv[x.i]?(F.wp[x.i]?0:x.w2)+(F.fp[x.i]?0:x.c+x.v+x.x)+(F.tr[x.i]?0:x.f):0),0));
const rows=[['rcv','Bank credits profit to '+F.cust+' (after WHT at source)',r2(r.g-r.w),fm(r.g)+' gross − '+fm(r.w)+' WHT at source ('+F.wht+'%)'],['wp','Final withholding tax remitted to KRA',-r.w2,F.wht+'% × '+fm(r.g)+' gross'],['fp','Custody fee + VAT + excise paid to '+F.cust,-r2(r.c+r.v+r.x),fm(F.P)+' × '+F.cf+'% ÷ 12 = '+fm(r.c)+' · VAT '+fm(r.v)+' · excise '+fm(r.x)],['tr','SIBK profit-share transferred to office account',-r.f,(100-F.share)+'% of net distributable '+fm(r.n)]];
let run=op;const trs=rows.map((x,q)=>{run=r2(run+x[2]);const d=F[x[0]][k];return `<tr><td>${q+1}</td><td><b>${x[1]}</b><div class="muted">${x[3]}</div></td><td class="num ${x[2]<0?'red':'green'}">${x[2]<0?'−':'+'}${fm(Math.abs(x[2]))}</td><td class="num">${fm(run)}</td><td>${d?P('g','Done'):r.st!=='posted'?P('c','Waiting for month-end'):P('a','To do')}</td><td>${d?'':`<button class="secondary" data-act="c_${x[0]}">Do this step</button>`}</td></tr>`}).join('');
let rb=0;const led=J.filter(j=>j.st==='posted').flatMap(j=>j.pairs.filter(p=>p[0]===1000||p[1]===1000).map(p=>{const i=p[0]===1000;rb=r2(rb+(i?p[2]:-p[2]));return `<tr><td>${dt(j.date)}</td><td>${p[3]}</td><td class="num green">${i?fm(p[2]):''}</td><td class="num red">${i?'':fm(p[2])}</td><td class="num"><b>${fm(rb)}</b></td></tr>`}));
$('#custWB').innerHTML=`<div class="head2"><h3>Custody cash account — the monthly routine</h3><span class="pill pb">${F.cust} · ${F.client} · ${c}</span></div>
<div class="formula" style="margin:10px 0;font-size:12px">${F.bank} pays profit <b>net of WHT at source</b> → credited to ${F.cust} → cash balance = profit received + running balance → pays <b>final WHT (KRA)</b> · <b>custody fee + VAT + excise</b> · <b>SIBK share → office account</b> · other client payments</div>
<div class="stat-grid" style="grid-template-columns:repeat(4,1fr)"><div class="stat"><span>Custody cash balance now</span><b>${M(B[1000])}</b></div><div class="stat"><span>Opening balance — ${r.lab}</span><b>${M(op)}</b></div><div class="stat"><span>Still to pay out of this cash</span><b class="amber">${M(due)}</b></div><div class="stat"><span>Client's free cash after dues</span><b class="green">${M(r2(B[1000]-due))}</b></div></div>
<div class="toolbar" style="margin-top:12px"><span class="muted">Month</span><select id="cwSel">${S.map(x=>`<option value="${x.i}" ${x.i===k?'selected':''}>${x.lab}</option>`).join('')}</select>${r.st!=='posted'?'<button class="secondary" data-act="c_post">Approve month-end accrual</button>':P('g','Accrual approved')}<div class="spacer"></div><button class="primary" data-act="c_run">Run this month's routine</button><button class="secondary" data-act="c_all">Run all due months</button></div>
<table><thead><tr><th>#</th><th>Step — ${r.lab}</th><th class="num">Amount</th><th class="num">Cash balance after</th><th>Status</th><th></th></tr></thead><tbody><tr><td></td><td><b>Opening running balance</b></td><td></td><td class="num">${fm(op)}</td><td></td><td></td></tr>${trs}</tbody><tfoot><tr><td></td><td><b>Closing balance carried to next month</b><div class="muted">= opening + client's net profit (${fm(r.cl)})</div></td><td></td><td class="num"><b>${fm(r2(op+r.cl))}</b></td><td></td><td></td></tr></tfoot></table>
<div class="toolbar" style="margin-top:12px"><span class="muted">Other money transaction from custody cash</span><input id="cwDesc" placeholder="Narration e.g. Client withdrawal"><input id="cwAmt" type="number" placeholder="Amount ${c}" style="min-width:120px"><button class="secondary" data-act="c_oth">Pay from custody cash</button></div>
<div class="section-title">CUSTODY ACCOUNT STATEMENT — ${F.cust.toUpperCase()} · ${F.client.toUpperCase()}</div><table><thead><tr><th>Date</th><th>Movement</th><th class="num">Money in</th><th class="num">Money out</th><th class="num">Balance</th></tr></thead><tbody>${led.join('')}</tbody></table>`}
/* ---------- workbook-style statements: TB, Income Statement, Balance Sheet ---------- */
function renderFS(S,J,Po){
const c=F.ccy,cl=F.client,kes=F.fsKes&&c==='USD',fx=F.fx||129,post=S.filter(x=>x.st==='posted').map(x=>x.i),
k=F.asof==null?(post.length?Math.max(...post):-1):Math.min(F.asof,S.length-1),cut=k>=0?S[k].e:F.start,ps=Po.filter(x=>x.i<=k),
sv=q=>r2(ps.reduce((t,x)=>t+x[q],0)),Bk=bal(J.filter(j=>j.date<=cut)),wd=r2(F.oth.filter(o=>o.e<=cut).reduce((t,o)=>t+o.amt,0)),
g=sv('g'),w=sv('w'),w2=sv('w2'),cc=sv('c'),vt=sv('v'),ex=sv('x'),f=sv('f'),ap=r2(-(Bk[2200]+Bk[2210]+Bk[2220]+Bk[2230])),fpay=r2(f-Bk[1010]),
led=ac=>J.filter(j=>j.st==='posted'&&j.date<=cut).flatMap(j=>j.pairs.flatMap(p=>[ac.includes(p[0])?[j.date,j.id,p[3],p[2],0]:null,ac.includes(p[1])?[j.date,j.id,p[3],0,p[2]]:null].filter(Boolean))),
mon=(q,cr)=>ps.map(x=>[x.e,jeId(x),x.lab,cr?0:x[q],cr?x[q]:0]);
const T=[['cash','Assets','Custody Account — '+F.cust+' ('+c+')',Bk[1000],0,()=>led([1000])],['fd','Assets','Wakala Fixed Deposit Account — '+F.bank,Bk[1250],0,()=>led([1250])],['ai','Assets','Accrued Income (profit receivable, net of source WHT)',Bk[1300],0,()=>led([1300])],
['ap','Liabilities','Accounts Payable — custody fee, VAT, excise, final WHT',0,ap,()=>led([2200,2210,2220,2230])],['fp','Liabilities','Fund management fee payable — SIBK',0,fpay,()=>mon('f',1).concat(led([1010]).filter(r=>r[3]))],
['ctf','Client Trust Funds','Client Trust Funds: '+cl,0,F.P,()=>[[F.start,'JE-0001','Client receipt into custody',0,F.P]]],
['inc','Income','Wakala Fixed Deposit Income (gross profit)',0,g,()=>mon('g',1)],['e1','Fund Management Costs','Fixed Deposit mgt fee — SIBK profit-share',f,0,()=>mon('f')],
['e2','Other Expenses','Withholding tax — at source',w,0,()=>mon('w')],['e3','Other Expenses','Withholding tax — final',w2,0,()=>mon('w2')],['e4','Other Expenses','Custody fee',cc,0,()=>mon('c')],['e5','Other Expenses','VAT on custody fee',vt,0,()=>mon('v')],['e6','Other Expenses','Excise duty on custody fee',ex,0,()=>mon('x')],
['wd','Distributions','Profit paid out to client (withdrawals)',wd,0,()=>F.oth.filter(o=>o.e<=cut).map(o=>[o.e,'JO',o.desc,o.amt,0])]];
const cell=a=>`<td class="num">${a?fm(a):'—'}</td>`+(kes?`<td class="num">${a?fm(afx):'—'}</td>`:''),hdr=l=>`<th class="num">${l}</th>`+(kes?`<th class="num">KES @${fx}</th>`:''),
rowk=(key,lab,cols)=>`<tr class="fsr" data-act="fsd" data-k="${key}" ${F.drill===key?'style="background:#fbf3e1"':''}><td>${lab}</td>${cols}</tr>`,tt=(lab,v)=>`<tr><td><b>${lab}</b></td>${cell(v).replace(/<td class="num">/g,'<td class="num"><b>').replace(/</td>/g,'</b></td>')}</tr>`,
chk=d=>Math.abs(d)<.01?P('g','Balanced — variance 0.00'):P('r','Variance '+fm(d)),
tools=(mode,id,nm)=>`<div class="toolbar"><span class="muted">As at</span><select class="fsSel">${S.map(y=>`<option value="${y.i}" ${y.i===k?'selected':''}>${y.lab} month-end${y.st==='posted'?'':' (not posted)'}</option>`).join('')}</select>${mode?`<select id="fsMode"><option value="y">Cumulative to date</option><option value="m" ${F.fsMode==='m'?'selected':''}>Selected month only</option></select>`:''}${c==='USD'?`<label class="muted"><input type="checkbox" id="fsKes" ${kes?'checked':''}> Also show KES @</label><input id="fsFx" type="number" value="${fx}" style="width:72px">`:''}<button class="secondary" onclick="exportTable('${id}','${nm}')">Excel</button></div>`,
hd=t=>`<div class="card"><div class="head2"><div><h3>${t}</h3><div class="muted">${cl} Trust Fund Account · As at ${dt(cut)} · ${c}</div></div></div>`,
drill=()=>{const t=T.find(y=>y[0]===F.drill);if(!t)return '<p class="muted">Click any line to open its ledger and see which postings make up the balance.</p>';let run=0;const rs=t[5]().sort((a,b)=>a[0]<b[0]?-1:a[0]>b[0]?1:0).map(r=>{run=r2(run+r[3]-r[4]);return `<tr><td>${dt(r[0])}</td><td>${r[1]}</td><td>${r[2]}</td><td class="num">${r[3]?fm(r[3]):''}</td><td class="num">${r[4]?fm(r[4]):''}</td><td class="num">${fm(Math.abs(run))} ${run>=0?'Dr':'Cr'}</td></tr>`}).join('');return `<div class="section-title">LEDGER — ${t[2].toUpperCase()} <button class="secondary" data-act="fsd" data-k="">Close</button></div><table><thead><tr><th>Date</th><th>Ref</th><th>Narrative</th><th class="num">Debit</th><th class="num">Credit</th><th class="num">Balance</th></tr></thead><tbody>${rs||'<tr><td colspan="6" class="muted">No postings yet</td></tr>'}</tbody></table>`};
/* Trial balance */
let sec='',td=0,tc=0;const tbr=T.map(t=>{td+=t[3];tc+=t[4];const h=t[1]!==sec?(sec=t[1],`<tr><td colspan="${1+(kes?4:2)}"><b>${sec}</b></td></tr>`):'';return h+rowk(t[0],t[2],cell(t[3])+cell(t[4]))}).join('');
pn('tb').innerHTML=hd('Trial Balance')+tools(0,'tbTable','trial-balance.csv')+`<table id="tbTable"><thead><tr><th>Account</th>${hdr('Debit')}${hdr('Credit')}</tr></thead><tbody>${tbr}</tbody><tfoot><tr><td><b>TOTAL</b></td>${cell(r2(td))}${cell(r2(tc))}</tr><tr><td>Variance (credit − debit) ${chk(td-tc)}</td><td></td><td></td></tr></tfoot></table>${drill()}</div>`;
/* Income statement */
const ms=F.fsMode==='m'&&k>=0,iv=q=>ms?(S[k].st==='posted'?S[k][q]:0):sv(q),inc=iv('g'),mf=iv('f'),oe=[['e2','Withholding tax — at source',iv('w')],['e3','Withholding tax — final',iv('w2')],['e4','Custody fee',iv('c')],['e5','VAT on custody fee',iv('v')],['e6','Excise duty on custody fee',iv('x')]],
ot=r2(oe.reduce((t,y)=>t+y[2],0)),te=r2(mf+ot),ni=r2(inc-te);
pn('pl').innerHTML=hd('Income Statement — '+(ms?S[k].lab:'cumulative to '+(k>=0?S[k].lab:'date')))+tools(1,'plTable','income-statement.csv')+`<table id="plTable"><thead><tr><th>Income / Expense</th>${hdr(c)}</tr></thead><tbody><tr><td colspan="${kes?3:2}"><b>Income</b></td></tr>${rowk('inc','Wakala Fixed Deposit Income',cell(inc))}${tt('Total Income',inc)}<tr><td colspan="${kes?3:2}"><b>Expenses</b></td></tr><tr><td colspan="${kes?3:2}"><i>Fund Management Costs</i></td></tr>${rowk('e1','Fixed Deposit mgt fee — SIBK profit-share',cell(mf))}<tr><td colspan="${kes?3:2}"><i>Other Expenses (tax &amp; custody)</i></td></tr>${oe.map(y=>rowk(y[0],y[1],cell(y[2]))).join('')}${tt('Total Expenses',te)}${tt('Net Income — '+cl,ni)}</tbody></table>${drill()}<p class="muted">Net income is what accrues to the client's account; SIBK's profit-share is a fund management cost, as in the Rayaan workbook.</p></div>`;
/* Balance sheet */
const cashs=[['BOA Custody','KES'],['BOA Custody','USD'],['Absa Custody','USD'],['Absa Custody','KES']].map(([b,cu])=>b===F.cust&&cu===c?rowk('cash',b+' Account — '+cu,cell(Bk[1000])):`<tr><td>${b} Account — ${cu}</td>${cell(0)}</tr>`).join(''),
ta=r2(Bk[1000]+Bk[1250]+Bk[1300]),nic=r2(g-(w+w2+cc+vt+ex+f)),eq=r2(F.P+nic-wd),tl=r2(ap+fpay),tle=r2(tl+eq),sh=t=>`<tr><td colspan="${kes?3:2}"><b>${t}</b></td></tr>`;
pn('bs').innerHTML=hd('Statement of Financial Position')+tools(0,'bsTable','balance-sheet.csv')+`<table id="bsTable"><thead><tr><th>Line</th>${hdr(c)}</tr></thead><tbody>${sh('Current Assets — Custody Accounts')}${cashs}${sh('Other Current Assets')}${rowk('fd','Wakala Fixed Deposit Account — '+F.bank+' ('+c+')',cell(Bk[1250]))}${rowk('ai','Accrued Income',cell(Bk[1300]))}${tt('Total Assets',ta)}${sh('Current Liabilities')}${rowk('ap','Accounts Payable',cell(ap))}${rowk('fp','Fund management fee payable — SIBK',cell(fpay))}${tt('Total Current Liabilities',tl)}${sh('Equity')}${rowk('ctf','Client Investment Fund — '+cl,cell(F.P))}<tr><td>Net Income for the period</td>${cell(nic)}</tr>${wd?rowk('wd','Less: profit paid out to client',cell(-wd)):''}${tt('Total Equity',eq)}${tt('Total Equity & Liabilities',tle)}<tr><td>Variance (assets − equity &amp; liabilities) ${chk(ta-tle)}</td><td></td></tr></tbody></table>${drill()}</div>`}
/* ---------- master render ---------- */
function renderAll(){const S=sched();if(!S.length){toast('Maturity date must be after the start date');return}
const J=journals(S),B=bal(J),L=lines(S),Po=S.filter(r=>r.st==='posted'),Pe=S.filter(r=>r.st==='pending'),c=F.ccy,cl=F.client,r=S[Math.min(F.sel,S.length-1)],sel=r,net=r2(Po.reduce((t,x)=>t+x.g-x.w,0)),tot=k=>sum(Po,k),dueOpen=S.filter(x=>x.due&&!x.st).length;
renderSteps(S);
/* FD workbench */
const b=basis(c);$('#fdFormula').innerHTML=`Monthly Gross Profit = Principal × Annual Profit Rate × (End date − Start date) ÷ ${b}<br><span class="muted" style="font-weight:600">${sel.lab}: ${dt(sel.e)} − ${dt(sel.a)} = ${sel.days} days → ${fm(F.P)} × ${F.rate}% × ${sel.days} ÷ ${b} = <b>${c} ${fm(sel.g)}</b></span>`;
$$('#fdSeg button').forEach(x=>x.classList.toggle('on',+x.dataset.view===F.view));
const C={1:[['Month',x=>'<b>'+x.lab+'</b>'],['Start',x=>dt(x.a)],['End',x=>dt(x.e)],['Days',x=>'#'+x.days,'days'],['Gross profit',x=>'#'+fm(x.g),'g'],['Cumulative gross',x=>'#'+fm(x.cum)]],2:[['Month',x=>'<b>'+x.lab+'</b>'],['Days',x=>'#'+x.days,'days'],['Gross profit',x=>'#'+fm(x.g),'g'],['WHT source '+F.wht+'%',x=>'#'+fm(x.w),'w'],['WHT final '+F.wht+'%',x=>'#'+fm(x.w2),'w2'],['Custody fee',x=>'#'+fm(x.c),'c'],['VAT '+F.vat+'%',x=>'#'+fm(x.v),'v'],['Excise '+F.exc+'%',x=>'#'+fm(x.x),'x'],['Total expenses',x=>'#'+fm(x.ex),'ex'],['Net distributable',x=>'#<b>'+fm(x.n)+'</b>','n']],3:[['Month',x=>'<b>'+x.lab+'</b>'],['Days',x=>'#'+x.days,'days'],['Gross profit',x=>'#'+fm(x.g),'g'],['Total expenses',x=>'#'+fm(x.ex),'ex'],['Net distributable',x=>'#'+fm(x.n),'n'],[cl+' '+F.share+'%',x=>'#<b>'+fm(x.cl)+'</b>','cl'],['SIBK '+(100-F.share)+'%',x=>'#'+fm(x.f),'f']]}[F.view];
$('#fdSched').innerHTML='<thead><tr>'+C.map(x=>'<th'+(x[2]?' class="num"':'')+'>'+x[0]+'</th>').join('')+'<th>Status / action</th></tr></thead><tbody>'+S.map(x=>`<tr class="clk ${x.i===F.sel?'sel':''}" data-i="${x.i}">`+C.map(f=>{const v=f[1](x);return v[0]==='#'?'<td class="num">'+v.slice(1)+'</td>':'<td>'+v+'</td>'}).join('')+'<td>'+actBtn(x)+'</td></tr>').join('')+'</tbody><tfoot><tr>'+C.map((f,k)=>k===0?'<td><b>Total</b></td>':f[2]?'<td class="num"><b>'+(f[2]==='days'?S.reduce((t,x)=>t+x.days,0):fm(sum(S,f[2])))+'</b></td>':'<td></td>').join('')+'<td></td></tr></tfoot>';
const W=[['Gross profit',sel.g,'#2b7c70',fm(F.P)+' × '+F.rate+'% × '+sel.days+' ÷ '+b],['− Withholding tax (at source)',-sel.w,'#c54848',fm(sel.g)+' × '+F.wht+'%'],['− Withholding tax (final)',-sel.w2,'#c54848',fm(sel.g)+' × '+F.wht+'%'],['− Custody fee',-sel.c,'#c54848',fm(F.P)+' × '+F.cf+'% ÷ 12'],['− VAT on fee',-sel.v,'#c54848',fm(sel.c)+' × '+F.vat+'%'],['− Excise duty on fee',-sel.x,'#c54848',fm(sel.c)+' × '+F.exc+'%'],['= Net distributable',sel.n,'#1c665b','Gross − all expenses'],[cl+' ('+F.share+'%)',sel.cl,'#3474bb','Net × '+F.share+'%'],['SIBK ('+(100-F.share)+'%)',sel.f,'#b78335','Net − client share']];
$('#fdBreak').innerHTML=`<div class="card" style="box-shadow:none"><div class="head2"><h3>${sel.lab} — how the gross profit becomes the client's share</h3><div class="actions"><button class="secondary" data-act="prev" data-i="${sel.i}">Preview journal</button>${actBtn(sel)}</div></div>`+W.map(w=>`<div class="wfr"><div>${w[0]}<small>${w[3]}</small></div><div class="wfb"><i style="width:${Math.max(1.5,Math.abs(w[1])/sel.g100)}%;background:${w[2]}"></i></div><div class="num"><b>${w[1]<0?'−':''}${fm(Math.abs(w[1]))}</b> ${c}</div></div>`).join('')+'</div>';
$('#fdPeriod').innerHTML=S.map(x=>`<option value="${x.a.slice(0,7)}" ${x.i===F.sel?'selected':''}>${x.lab}</option>`).join('');
const kv=$$('#fd .grid.g4 .value');kv[0].textContent=M(F.P);kv[1].textContent=F.rate+'%';kv[2].textContent=F.cust;$$('#fd .toolbar .muted')[1].textContent='Gross = Principal × Rate × (End − Start) ÷ 360 (USD) / 365 (KES)';
fill($('#fdRegister'),[['WD-0001',F.bank,F.cust+' · '+c+' client account',c+' '+fm(F.P),F.rate+'%',dt(F.start),dt(F.mat),'#<span class="fdProfit">—</span>','<button class="secondary" data-act="step" data-i="2">Open schedule</button>']]);
calcFD();
/* Orders */
fill($('#orders table'),[[F.ord,cl+' / '+cl+' Wakala Portfolio','Wakala FD — '+F.bank,'Place','#'+M(F.P),'A. Mwangi (Dealer)','H. Noor (Head of Investments)',P('g','Executed')]]);
$('#ordTicket').innerHTML=`<div class="head2"><h3>${F.ord} · Wakala fixed deposit — executed ${dt(F.start)}</h3>${P('g','Executed')}</div><div class="stat-grid" style="margin-top:10px"><div class="stat"><span>Client / portfolio</span><b>${cl}</b></div><div class="stat"><span>Amount</span><b>${M(F.P)}</b></div><div class="stat"><span>Rate · tenor</span><b>${F.rate}% · ${dt(F.start)} → ${dt(F.mat)}</b></div><div class="stat"><span>Custodian</span><b>${F.cust}</b></div><div class="stat"><span>Maker → checker</span><b>Mwangi → Noor</b></div></div><div class="actions" style="margin-top:12px"><span class="muted" style="align-self:center">Next stage after execution: monthly profit calculation.</span><button class="primary" data-act="step" data-i="2">Calculate monthly profit</button></div>`;
/* Dashboard */
const d=$$('#dashboard .grid.g4 > .card .value'),last=Po[Po.length-1]||S[0],ab=F.cust==='Absa Custody'?K(F.P):0;d[0].textContent='KSh '+fm(K(F.P));d[1].textContent='USD '+fm(K(F.P)/fx());d[2].textContent=F.rate+'%';d[3].textContent='KSh '+fm(K(F.PF.rate/100));d[4].textContent='KSh '+fm(K(last.f));d[5].textContent='KSh '+fm(F.cust==='BOA Custody'?K(F.P):0);d[6].textContent='KSh '+fm(ab);
fill($$('#dashboard table')[0],[['Wakala Fixed Deposit',cl,c,'#'+fm(F.P),'#'+fm(K(F.P)),F.cust,F.rate+'%',(100-F.share)+'% of net profit']]);
const g2=$$('#dashboard .grid.g2'),mx=Math.max(...S.map(x=>x.n));
g2[0].children[0].innerHTML='<div class="head2"><h3>Asset Allocation</h3><span class="pill pg">Live</span></div><div class="row"><span>Wakala Fixed Deposits</span><b>100%</b></div><div class="progress"><i style="width:100%"></i></div><div class="row muted"><span>Sukuk · Property · Special Funds · Financing</span><b>0%</b></div>';
const al=$$('.alert b',g2[0].children[1]);[0,0,F.matured?0:1,dueOpen+Pe.length,F.asOf<F.mat&&(D(F.mat)-D(F.asOf))/864e5<=30?1:0].forEach((v,i)=>al[i].textContent=v);$('.pill',g2[0].children[1]).textContent=(dueOpen+Pe.length)+' actions';
g2[1].children[0].innerHTML='<h3>Monthly net profit — '+cl+' ('+c+')</h3><div class="barset">'+S.map(x=>`<div class="baritem"><b>${fm(x.n)}</b><i style="height:${Math.max(4,x.n/mx110)}px;opacity:${x.st==='posted'?1:.4}"></i>${x.lab.slice(0,3)}</div>`).join('')+'</div><p class="muted">Solid = approved and posted · faded = projected or awaiting approval</p>';
fill($('table',g2[1].children[1]),[[F.cust,'#'+fm(K(B[1000])),'0%',P('g','Reconciled')]]);
/* Static registers */
fill($('#clientsTable'),[['CL-0001',cl,'Private Wealth',1,'KSh '+fm(K(F.P)),'Complete','Medium','Active']]);
fill($('#funds table'),[['<b>'+cl+' Wakala Portfolio</b>',cl,'Income',c,'#'+fm(F.P),F.cust,'Daily','Active']]);
fill($('#ips table'),[['IPS-0001',cl+' Wakala Portfolio','2%','0%','0%','0%','31 Dec 2026','Active']]);
$('#pipeDone').innerHTML='<h3>Executed — Monitoring</h3><div class="alert">Wakala FD — '+cl+' <span class="muted">('+F.bank+')</span> <b>'+M(F.P)+'</b></div>';
fill($('#approvals table'),Pe.map(x=>['Month-end profit batch — '+x.lab+' ('+jeId(x)+')','#'+M(x.n),'Fund Accountant','Head of Operations','Finance Director','Awaiting checker','1 day','<button class="primary" data-act="approve" data-i="'+x.i+'">Approve</button> <button class="secondary" data-act="prev" data-i="'+x.i+'">View</button>']));
$('#approvalsBadge').textContent=Pe.length;
fill($('#compliance table'),[['Custodian confirmation of Wakala placement','CMA','Per trade',dt(F.start),P('g','Complete'),'—'],['WHT (source and final) certificates reconciled to gross profit','KRA','Monthly','15 of next month',Po.length===S.length?P('g','Complete'):P('a','In progress'),'—'],['VAT & excise on custody fees remitted','KRA','Monthly','20 of next month',Po.length?P('a','In progress'):P('c','Not started'),'—']]);
$('#admParams').innerHTML='<h3>Fee &amp; Tax Parameters</h3>'+[['WHT on gross profit (source + final)',F.wht+'% × 2'],['Custody fee (on principal)',F.cf+'% ÷ 12'],['VAT on custody fee',F.vat+'%'],['Excise on custody fee',F.exc+'%'],['Client / SIBK share',F.share+' / '+(100-F.share)],['Day count',c+' ÷ '+b+(F.incl?' inclusive':' (End − Start)')]].map(x=>'<div class="metric-line"><span>'+x[0]+'</span><b>'+x[1]+'</b></div>').join('')+'<button class="secondary" style="margin-top:8px" data-act="go" data-p="fd">Edit in Wakala FD workbench</button>';
['custody','risk','shariah'].forEach(id=>{const pg=id==='custody'?$('#custOld'):document.getElementById(id),tab=$('.tabs button.on',pg);if(id==='custody'){const cnt=(M(B[1300])!==M(0)?1:0);fill($('table',pg),[[F.cust+' cash',M(B[1000]),M(B[1000]),'0.00','Statement agrees','Custody Ops',P('g','Matched')],['Wakala FD principal',M(B[1250]),M(F.matured?0:F.P),'0.00','Bank confirmation agrees','Investments',P('g','Matched')],['Accrued profit receivable (net of WHT)',M(B[1300]),M(0),M(B[1300]),B[1300]?'Bank credits profit at maturity':'Settled','Treasury',B[1300]?P('a','Timing'):P('g','Matched')],['Custody fee + VAT + excise payable',M(-(B[2200]+B[2210]+B[2220])),M(-(B[2200]+B[2210]+B[2220])),'0.00','Custodian invoice agrees','Fund Accountant',P('g','Matched')]]);const st=$$('.stat b',pg);st[0].textContent=M(-B[2100]);st[1].textContent=M(B[1000]+B[1250]);st[2].textContent=M(B[1300]);st[3].textContent=4-cnt;st[4].textContent=cnt}else if(tab)fill($('table',pg),tabRows(id,tab.textContent.trim())||[])});
/* Income & cash, maturity, valuation */
const cv=$$('#cash .grid.g4 .value'),proceeds=r2(F.P+S.reduce((t,x)=>t+(F.rcv[x.i]?0:x.g-x.w),0)),dl=(D(F.mat)-D(F.asOf))/864e5,cash=K(B[1000]);cv[0].textContent='KSh '+fm(cash);cv[1].textContent='KSh '+fm(K(tot('g')));cv[2].textContent=dl>=0&&dl<=30&&!F.matured?'KSh '+fm(K(proceeds)):'KSh 0.00';cv[3].textContent='KSh 0.00';
fill($('#cash table'),[['Wakala profit — '+cl+' (net of WHT)','#'+M(sum(S,'g')-sum(S,'w')),'#'+M(net),'#'+M(RC(S)),'#'+M(net-RC(S)),net-RC(S)<.005?P('g','Received'):P('a','Accruing')],['SIBK profit-share income','#'+M(sum(S,'f')),'#'+M(tot('f')),'#'+M(TR(S)),'#'+M(tot('f')-TR(S)),tot('f')-TR(S)<.005?P('g','Transferred'):P('a','Accruing')]]);
const mv=$$('#maturity .grid.g3 .value'),bk=F.matured?[0,0,0]:dl<=30?[proceeds,0,0]:dl<=90?[0,proceeds,0]:[0,0,proceeds];mv.forEach((v,i)=>v.textContent='KSh '+fm(K(bk[i])));
fill($('#maturity table'),[['WD-0001 · '+F.bank,'Wakala FD',cl+' Wakala Portfolio','#'+M(F.P),dt(F.mat),'#'+M(proceeds)+' <span class="muted">(net of WHT)</span>',F.matured?P('g','Redeemed'):'<button class="primary" data-act="mat">Redeem at maturity</button> <button class="secondary" data-act="roll">Rollover</button>']]);
const va=$$('#valuation .valAsset'),vl=$$('#valuation .valLiab');va[0].value=Math.round(K(F.matured?0:F.P+B[1300]));vl[0].value=Math.round(K(tot('f')));vl[1].value=Math.round(K(tot('c')+tot('v')+tot('x')));calcValuation();
renderAcct(S,J,B,L,Po,Pe,net);renderCust(S,J,B);calcFD()}
function renderAcct(S,J,B,L,Po,Pe,net){const c=F.ccy,cl=F.client,sel=S[Math.min(F.sel,S.length-1)],ch=$$('#accounting .kpi-chip b'),tot=k=>sum(Po,k),pr=(x,y)=>x.map(z=>z);
[KS(F.P),KS(F.PF.rate/100),KS(Po.length?Po[Po.length-1].f:S[0].f),F.rate+'%',KS(F.cust==='BOA Custody'?F.P:0),KS(F.cust==='Absa Custody'?F.P:0)].forEach((v,i)=>ch[i].textContent=v);
const h=pn('home');fill($$('table',h)[0],[[F.cust+' — '+c+' Client Account',F.cust,c,'#'+fm(B[1000]),P('g','Reconciled')]]);
const mb=$$('.metric-line b',h);mb[0].textContent=1;mb[1].textContent=Pe.length;mb[2].textContent=Po.length&&!F.matured?Po.length:0;mb[3].textContent=Po.length;mb[4].textContent=Pe.length;
const bars=[['Gross profit',tot('g'),'#2b7c70'],['WHT',tot('w'),'#c54848'],['Custody+VAT+excise',tot('c')+tot('v')+tot('x'),'#c54848'],['Client net',tot('cl'),'#3474bb'],['SIBK share',tot('f'),'#b78335']],mx=Math.max(1,...bars.map(x=>x[1]));
$('.accounting-bars',h).innerHTML=bars.map(x=>`<div><i style="height:${Math.max(6,x[1]/mx120)}px;background:${x[2]}"></i><span>${x[0]}</span><b>${fm(x[1])}</b></div>`).join('');
const rw=pairs(sel).map(p=>`<tr><td>${AN(p[0])}</td><td>${AN(p[1])}</td><td class="num">${fm(p[2])}</td><td>${p[3]}</td></tr>`).join('');
$('#accMonth').innerHTML=`<div class="ahc-title"><div><span class="ahc-kicker">MONTH-END POSTING</span><h3>Journal entries — ${sel.lab} · ${cl}</h3></div><div class="actions"><select id="accMonthSel">${S.map(x=>`<option value="${x.i}" ${x.i===F.sel?'selected':''}>${x.lab}</option>`).join('')}</select>${actBtn(sel)}</div></div><table><thead><tr><th>Debit</th><th>Credit</th><th class="num">${c}</th><th>Basis</th></tr></thead><tbody>${rw}</tbody></table><p class="muted">Gross profit ${M(sel.g)} → WHT, custody fee, VAT and excise → net distributable ${M(sel.n)} → ${cl} ${M(sel.cl)} / SIBK ${M(sel.f)}. Entries reach the GL, trial balance, P&amp;L and statements only after checker approval.</p>`;
const bk=J.filter(j=>j.st==='posted').flatMap(j=>j.pairs.filter(p=>p[0]===1000||p[1]===1000).map(p=>[j.date,p[3],j.id,p[0]===1000?'#'+fm(p[2]):'—',p[1]===1000?'#'+fm(p[2]):'—',AN(p[0]===1000?p[1]:p[0])]));
fill(tb('banking'),bk.map(x=>[dt(x[0]),F.cust+' — '+c,x[2],x[1],c,x[3],x[4],x[5],P('g','Reconciled'),'<button class="secondary" data-act="jv" data-id="'+x[2]+'">View</button>']));
fill(tb('receivables'),Po.map(x=>['WPR-'+jeId(x).slice(3),F.bank,'Accrued profit (net of WHT)',dt(F.mat),c,'#'+fm(x.g-x.w),'#'+fm(F.rcv[x.i]?x.g-x.w:0),'#'+fm(F.rcv[x.i]?0:x.g-x.w),F.rcv[x.i]?P('g','Received in custody'):P('a','Accrued'),'<button class="secondary" data-act="jv" data-id="'+jeId(x)+'">Journal</button>']));
const st=$$('.stat b',pn('receivables'));st[0].textContent=F.matured?0:Po.length;st[1].textContent=M(F.matured?0:net);st[2].textContent=st[3].textContent=st[4].textContent=M(0);
fill(tb('payables'),Po.map(x=>['CF-'+jeId(x).slice(3),F.cust,'Custody fee + VAT + excise',dt(ISO(new Date(D(x.e).getTime()+15864e5))),c,'#'+fm(x.c+x.v+x.x),'#'+fm(F.fp[x.i]?x.c+x.v+x.x:0),'#'+fm(F.fp[x.i]?0:x.c+x.v+x.x),F.fp[x.i]?P('g','Paid'):P('a','Due'),'<button class="secondary" onclick="openAccountingForm('billpayment')">Pay</button>']));
const ps=$$('.stat b',pn('payables'));ps[0].textContent=Po.length;ps[1].textContent=0;ps[2].textContent=0;ps[3].textContent=M(0);ps[4].textContent=M(tot('c')+tot('v')+tot('x'));
fill(tb('journals'),J.map(j=>[j.id,dt(j.date),j.src,j.narr,'#'+fm(j.amt),'#'+fm(j.amt),j.st==='posted'?'Fund Accountant':'Fund Accountant',pill(j.st),(j.st==='pending'?'<button class="primary" data-act="approve" data-i="'+j.mo+'">Approve</button> ':'')+'<button class="secondary" data-act="jv" data-id="'+j.id+'">View lines</button>']));
fill(tb('gl'),J.flatMap(j=>j.pairs.map((p,k)=>[dt(j.date),j.id+'-'+(k+1),p[3],AN(p[0]),AN(p[1]),'#'+fm(p[2]),c,pill(j.st)])));
const ty={Receipt:'pg',Investment:'pb',Profit:'pg',Fee:'pa',Withdrawal:'pr'};
fill($('#fundsLedger'),L.map((l,k)=>[dt(l.d),cl,cl+' Wakala Portfolio',P(ty[l.t],l.t),l.ref,c,'#'+(l.rc?fm(l.rc):'—'),'#'+(l.inv?fm(l.inv):'—'),'#'+(l.pr?fm(l.pr):'—'),'#'+(l.fee?fm(l.fee):'—'),'#'+(l.wd?fm(l.wd):'—'),'#'+(l.st==='posted'?fm(l.cl):'pending')]));
fill($('#txnTable'),L.map((l,k)=>['TXN-'+String(k+1).padStart(4,'0'),dt(l.d),cl,cl+' Wakala Portfolio',l.t,l.ref+' / '+l.n,c,'#'+fm(l.rc||l.inv||l.pr||l.fee||l.wd),l.t==='Withdrawal'?GL(2100,[1000]):l.t==='Fee'?GL(2100,[2200,2210,2220,2230,4400,1300]):l.t==='Profit'?GL(1300,[2100]):l.t==='Receipt'?GL(1000,[2100]):GL(1250,[1000]),l.st==='posted'?P('g','Posted'):P('a','Pending'),'Fund Accountant / Head of Ops']));
const pl=L.filter(l=>l.st==='posted'),sm=k=>r2(pl.reduce((t,l)=>t+(l[k]||0),0)),cv=$$('.grid.g4 .value',pn('statements'));
[0,sm('rc'),sm('inv'),sm('pr'),sm('fee'),sm('wd'),0,r2(sm('rc')-sm('inv')+sm('pr')-sm('fee')-sm('wd'))].forEach((v,i)=>cv[i].textContent=M(v));
fill($$('table',pn('statements')).pop(),pl.map(l=>[dt(l.d),l.t,l.ref+' · '+l.n,c,'#'+(l.inv||l.fee||l.wd?fm(l.inv||l.fee||l.wd):'—'),'#'+(l.rc||l.pr?fm(l.rc||l.pr):'—'),'#'+fm(l.cl)]));
const rm=$$('#reportModal .card b');[0,sm('rc'),sm('inv'),sm('pr'),sm('fee'),sm('wd'),r2(sm('rc')-sm('inv')+sm('pr')-sm('fee')-sm('wd'))].forEach((v,i)=>{if(rm[i])rm[i].textContent=M(v)});
const fmv=$$('.metric-line b',pn('funds'));fmv[0].textContent=0;fmv[1].textContent=Pe.length;fmv[2].textContent=S.filter(x=>x.due&&!x.st).length;fmv[3].textContent=0;
fill(tb('investments'),[['TR-0001','Wakala FD — '+F.bank,cl+' Wakala Portfolio',dt(F.start),dt(F.start),c,'#'+fm(F.P),'#'+fm(tot('g')),'#'+fm(F.matured?net:0),'#'+fm(F.matured?0:net),F.matured?P('g','Matured & settled'):P('a','Accruing to '+(Po.length?Po[Po.length-1].lab:'—'))]]);
const ex=r2(tot('c')+tot('v')+tot('x')),rc=$$('.split .card',pn('recon'));
rc[0].className='card recon-ok';$$('b',rc[0]).forEach((e,i)=>e.textContent=[M(-B[2100]),M(-B[2100]),M(0)][i]);
rc[1].className='card '+(B[1300]?'recon-break':'recon-ok');$$('b',rc[1]).forEach((e,i)=>e.textContent=[M(B[1300]),M(0),M(B[1300])][i]);$$('.metric-line b',rc[1])[2].className=B[1300]?'red':'green';$('.pill',rc[1]).outerHTML=B[1300]?P('a','Timing — settles '+dt(F.mat)):P('g','Matched');
fill(tb('recon'),[['Custodian cash','Ledger '+M(B[1000]),F.cust+' statement '+M(B[1000]),'#0.00','Auto',F.cust+' Ops',P('g','Matched')],['Wakala FD principal','Ledger '+M(B[1250]),'Bank confirmation '+M(F.matured?0:F.P),'#0.00','Auto','Investments',P('g','Matched')],['Accrued profit','Accrual '+M(B[1300]),'Bank receipts '+M(0),'#'+fm(B[1300]),'Manual','Treasury',B[1300]?P('a','Timing'):P('g','Matched')],['Custody fee','Ledger '+M(ex),'Invoice '+M(ex),'#0.00','Auto','Fund Accountant',P('g','Matched')]]);
renderFS(S,J,Po)}
init();renderAll();
})();

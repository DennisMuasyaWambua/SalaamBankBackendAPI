# -*- coding: utf-8 -*-
"""
Generates docs/Data-Protection-Overview.docx — a plain-language summary of
the system, the personal and business data it collects and generates, who
that data is about, and the safeguards in place around it.

Run with: python generate_data_protection_overview.py
(regenerate any time the write-up needs to change; this script is the
source of truth, the .docx is the output)
"""

from docx import Document
from docx.shared import Pt, Cm, RGBColor
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.oxml.ns import qn
from docx.oxml import OxmlElement
import datetime

NAVY = RGBColor(0x11, 0x2A, 0x46)
GREY = RGBColor(0x55, 0x55, 0x55)

doc = Document()

# ---- base styles -----------------------------------------------------
style = doc.styles["Normal"]
style.font.name = "Calibri"
style.font.size = Pt(11)
for section in doc.sections:
    section.left_margin = Cm(2.2)
    section.right_margin = Cm(2.2)
    section.top_margin = Cm(2)
    section.bottom_margin = Cm(2)


def shade_cell(cell, hex_color):
    shd = OxmlElement("w:shd")
    shd.set(qn("w:fill"), hex_color)
    cell._tc.get_or_add_tcPr().append(shd)


def set_cell_text(cell, text, bold=False, color=None, size=10):
    cell.text = ""
    p = cell.paragraphs[0]
    run = p.add_run(text)
    run.bold = bold
    run.font.size = Pt(size)
    if color:
        run.font.color.rgb = color


def h1(text):
    p = doc.add_heading(level=1)
    run = p.add_run(text)
    run.font.color.rgb = NAVY
    return p


def h2(text):
    p = doc.add_heading(level=2)
    run = p.add_run(text)
    run.font.color.rgb = NAVY
    return p


def body(text, italic=False, size=11, color=None, space_after=8):
    p = doc.add_paragraph()
    run = p.add_run(text)
    run.italic = italic
    run.font.size = Pt(size)
    if color:
        run.font.color.rgb = color
    p.paragraph_format.space_after = Pt(space_after)
    return p


def bullet(text, bold_lead=None):
    p = doc.add_paragraph(style="List Bullet")
    if bold_lead:
        r = p.add_run(bold_lead)
        r.bold = True
        p.add_run(text)
    else:
        p.add_run(text)
    p.paragraph_format.space_after = Pt(4)
    return p


def make_table(headers, rows, col_widths=None, header_color="112A46"):
    table = doc.add_table(rows=1, cols=len(headers))
    table.style = "Table Grid"
    table.alignment = WD_TABLE_ALIGNMENT.CENTER
    hdr = table.rows[0].cells
    for i, h in enumerate(headers):
        set_cell_text(hdr[i], h, bold=True, color=RGBColor(0xFF, 0xFF, 0xFF), size=10)
        shade_cell(hdr[i], header_color)
    for row in rows:
        cells = table.add_row().cells
        for i, val in enumerate(row):
            set_cell_text(cells[i], val, size=10)
    if col_widths:
        for row in table.rows:
            for i, w in enumerate(col_widths):
                row.cells[i].width = Cm(w)
    doc.add_paragraph().paragraph_format.space_after = Pt(2)
    return table


# =======================================================================
# Title
# =======================================================================
title = doc.add_paragraph()
title.alignment = WD_ALIGN_PARAGRAPH.CENTER
run = title.add_run("Fund Management System")
run.bold = True
run.font.size = Pt(22)
run.font.color.rgb = NAVY

subtitle = doc.add_paragraph()
subtitle.alignment = WD_ALIGN_PARAGRAPH.CENTER
run = subtitle.add_run("Data Protection Overview")
run.font.size = Pt(15)
run.font.color.rgb = GREY

meta = doc.add_paragraph()
meta.alignment = WD_ALIGN_PARAGRAPH.CENTER
run = meta.add_run(
    f"Salaam Investment Bank  |  Prepared {datetime.date.today():%d %B %Y}  |  Internal / Draft"
)
run.font.size = Pt(10)
run.italic = True
run.font.color.rgb = GREY

doc.add_paragraph()

intro = body(
    "This note describes, in plain language, the system Salaam Investment Bank uses to "
    "manage client funds and portfolios: what it does, what data it collects and produces, "
    "whose data that is, and the measures in place to protect it. It is written as a working "
    "reference for compliance, audit, and data-protection purposes — not as a technical "
    "specification. Figures, retention periods and formal registration details referenced "
    "below should be confirmed with Compliance and IT before this is filed externally.",
    italic=True,
    size=10.5,
    color=GREY,
)

# =======================================================================
# 1. About the system
# =======================================================================
h1("1. About the System")
body(
    "The Fund Management System is the Bank's internal platform for running its "
    "Shariah-compliant investment business end to end. It supports:"
)
bullet("Client onboarding, identity verification, and ongoing Know-Your-Customer (KYC) records;")
bullet("Anti-money-laundering, counter-terrorist-financing and counter-proliferation-financing "
       "(AML/CFT/CPF) risk scoring and sanctions/compliance screening;")
bullet("Financial risk assessment and the Board's risk-appetite limits;")
bullet("Client funds, portfolios, and investment orders — fixed deposits, private financing, "
       "sukuk, investment property, and foreign exchange;")
bullet("Full double-entry accounting for the funds under management, including profit "
       "calculation, fee billing, and client/firm statements;")
bullet("Regulatory reporting (including returns to the Capital Markets Authority); and")
bullet("An append-only audit trail of actions taken in the system.")

body(
    "The system is used exclusively by Bank staff — relationship managers, finance, "
    "compliance, and approving officers — acting on behalf of the Bank's clients. Clients do "
    "not log into it directly; client-facing output (statements, confirmations, reports) is "
    "produced from it and shared through the Bank's normal channels."
)

# =======================================================================
# 2. Data subjects
# =======================================================================
h1("2. Whose Data Is Involved (Data Subjects)")
make_table(
    ["Data subject", "Why their data is in the system"],
    [
        ("Clients (individuals)", "Investors who hold funds or portfolios with the Bank."),
        ("Clients (corporate / institutional)",
         "Companies, trusts and institutions investing through the Bank, including the "
         "individuals who act for them (directors, authorised signatories, beneficial owners)."),
        ("Counterparties", "Banks, custodians and other institutions the Bank places funds "
                            "with or transacts through on a client's behalf."),
        ("Bank staff / system users", "Employees who use the system to process, check, and "
                                       "approve transactions and records."),
    ],
    col_widths=[5.5, 10.5],
)

# =======================================================================
# 3. Data collected and generated
# =======================================================================
h1("3. Data Collected and Generated")
body(
    "Some data is captured directly (collected from the client or a counterparty at "
    "onboarding or during a transaction); other data is produced by the system itself as it "
    "processes that information (generated)."
)

h2("3.1  Collected — supplied by or about the client")
bullet("Identity details: full name, date of birth, nationality, national ID / passport number, "
       "and, for corporate clients, incorporation and beneficial-ownership details;")
bullet("Contact details: address, phone number, email;")
bullet("KYC and due-diligence documentation: identification documents, proof of address, "
       "source-of-funds / source-of-wealth information, and supporting compliance documents;")
bullet("Financial information: income, net worth, and other data used for the financial-risk "
       "assessment behind each client's investment limits;")
bullet("Screening inputs: names and identifiers checked against sanctions, PEP and adverse-media "
       "lists as part of compliance screening;")
bullet("Instructions and transaction details: deposits, withdrawals, and investment orders as "
       "placed by or on behalf of the client.")

h2("3.2  Generated — produced by the system")
bullet("Risk scores and ratings: AML/CFT/CPF risk score, financial risk rating, and the "
       "screening outcome recorded against each client;")
bullet("Portfolio and transaction records: holdings, orders, approvals, and the full "
       "double-entry accounting ledger behind them;")
bullet("Profit and fee calculations: month-by-month profit schedules, custody fees, management "
       "fees, and the client/firm split on each investment;")
bullet("Statements and reports: client statements, firm statements, trial balances, and "
       "regulatory returns, each produced from the underlying ledger;")
bullet("Audit records: a timestamped, append-only log of who did what and when — approvals, "
       "amendments, and reversals — kept as a permanent record rather than overwritten;")
bullet("User-activity records: sign-in and action history for Bank staff using the system.")

# =======================================================================
# 4. Why it is processed
# =======================================================================
h1("4. Why This Data Is Processed")
bullet("To verify a client's identity and meet Know-Your-Customer obligations before "
       "accepting them;")
bullet("To meet anti-money-laundering, counter-terrorism-financing and sanctions-screening "
       "obligations, on a continuing basis;")
bullet("To manage a client's funds and portfolio in line with their instructions and risk "
       "profile;")
bullet("To calculate, record and report the profit, fees and statements a client is entitled "
       "to see;")
bullet("To meet the Bank's own regulatory reporting obligations to the Capital Markets "
       "Authority and other regulators; and")
bullet("To maintain an accurate, auditable record of the Bank's handling of client funds.")

# =======================================================================
# 5. Safeguards
# =======================================================================
h1("5. Safeguards in Place")
body(
    "The system is built around a small number of deliberate controls, described below. "
    "Where a measure is a standing organisational policy (for example, data retention periods "
    "or formal data-protection registration) rather than something enforced by the system "
    "itself, that is noted — those should be confirmed directly with Compliance."
)

h2("5.1  Who can see and do what")
bullet(
    "Role-based access: every user is assigned a role, and every action in the system is "
    "gated by a specific permission tied to that role — a user can only reach the screens and "
    "actions their role grants.",
    bold_lead="",
)
bullet(
    "Segregation of duties (maker-checker): no single person can both raise and approve the "
    "same action. The person who captures a transaction, the person who checks it, and the "
    "person who approves it must be three different users — enforced by the system itself, "
    "with no exception for administrators."
)
bullet(
    "Authenticated sign-in: access requires signing in through the Bank's own Microsoft "
    "identity provider (single sign-on), so system access follows the same credential and "
    "account-lifecycle controls as the rest of the Bank's IT."
)

h2("5.2  Integrity of the record")
bullet(
    "Nothing is silently edited or deleted once posted: a mistake in a posted transaction is "
    "corrected by reversing it with an offsetting entry, not by rewriting history. The "
    "original entry, the reversal, and who made each remain on record."
)
bullet(
    "A separate, permanent audit trail records every significant action — who performed it, "
    "when, and what it changed — independent of the records it describes."
)
bullet(
    "Approvals (client onboarding, large transactions, report sign-off) follow a formal "
    "maker-checker-approver chain, so no change of consequence rests on one person's say-so."
)

h2("5.3  Technical safeguards")
bullet(
    "Traffic to the system is encrypted in transit (HTTPS) between users and the application, "
    "and between the application and its database."
)
bullet(
    "The system and its database run on infrastructure the Bank controls, rather than on a "
    "public-facing consumer service."
)
bullet(
    "Supporting documents (KYC files, compliance documents) are held in a document store "
    "separate from the operational database, referenced rather than duplicated across the "
    "system."
)
bullet(
    "Data is organised by client, portfolio and fund, so access to one client's records does "
    "not expose another's as a side effect."
)

h2("5.4  Organisational measures (policy-level — confirm current status with Compliance)")
bullet("Staff access is reviewed and should be revoked promptly on role change or exit;")
bullet("Data is retained only as long as needed for the client relationship and the Bank's "
       "regulatory record-keeping obligations, after which it should be archived or disposed "
       "of under the Bank's retention schedule;")
bullet("Any sharing of client data with a third party (a custodian, auditor or regulator) "
       "should be limited to what that purpose requires; and")
bullet("The system and its safeguards should be covered by the Bank's registration and "
       "obligations under the Data Protection Act, 2019 (Kenya), including the appointment "
       "of a Data Protection Officer where applicable.")

# =======================================================================
# 6. Summary table
# =======================================================================
h1("6. At a Glance")
make_table(
    ["Area", "Summary"],
    [
        ("Purpose of the system", "Manage client funds, portfolios and investments, and the "
                                   "accounting behind them, for Salaam Investment Bank."),
        ("Who uses it", "Bank staff only — clients do not have direct access."),
        ("Whose data it holds", "Clients (individual and corporate), their representatives, "
                                 "counterparties, and Bank staff."),
        ("Data collected", "Identity, contact, KYC/due-diligence, financial and instruction "
                            "data supplied by or about clients."),
        ("Data generated", "Risk scores, screening outcomes, transaction and accounting "
                            "records, profit/fee calculations, statements, reports and audit "
                            "logs."),
        ("Key safeguards", "Role-based permissions, maker-checker segregation of duties, "
                            "an immutable audit trail, encrypted transport, and "
                            "single-sign-on authentication."),
        ("Open items", "Confirm formal retention schedule, DPA registration status, and "
                        "third-party data-sharing terms with Compliance."),
    ],
    col_widths=[4.5, 11.5],
)

doc.add_paragraph()
footer = body(
    "Prepared as an internal working document. For a technical description of the system's "
    "architecture and data flows, see the Codebase Map maintained alongside the system's "
    "source code.",
    italic=True,
    size=9,
    color=GREY,
    space_after=0,
)

doc.save("Data-Protection-Overview.docx")
print("Saved Data-Protection-Overview.docx")

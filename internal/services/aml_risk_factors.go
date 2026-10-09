package services

// The risk factors a customer is assessed against, what each counts for, and
// the rule that turns the customer's own captured data into a rating for it.
//
// This is the firm's calibration of its own AML/CFT/CPF risk model, so it is
// data rather than constants: the risk and compliance desk retunes a weight
// or a rule as its understanding of the book changes, without a release. It
// is deliberately not the assessor's to touch — the routes that write here
// ask for aml_risk:configure, which only administrators and the
// risk/compliance desk hold, because whoever can move a weight or a rating
// rule can make any customer's score come out wherever suited them.
//
// Changing a weight or a rule changes what a future assessment scores. It
// never changes one already made: an assessment copies the weight each
// factor carried, and the rating each rule produced, onto its own rows.

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The factor codes the template assesses. Stable identities: an assessment
// records the code, so renaming a factor later leaves past assessments
// readable. Each is wired in aml_risk_assessment.go to the one field of the
// client's own file it is computed from.
const (
	AmlFactorCustomerType         = "CUSTOMER_TYPE"
	AmlFactorSourceOfWealth       = "SOURCE_OF_WEALTH"
	AmlFactorPoliticalExposure    = "POLITICAL_EXPOSURE"
	AmlFactorProductsUsed         = "INVESTMENT_PRODUCTS_USED"
	AmlFactorInstrumentComplex    = "INSTRUMENT_COMPLEXITY"
	AmlFactorCountryOfOperation   = "COUNTRY_OF_OPERATION"
	AmlFactorTransactionCountries = "TRANSACTION_COUNTRIES"
	AmlFactorExpectedActivity     = "EXPECTED_ACTIVITY_LEVEL"
	AmlFactorTransactionBehaviour = "TRANSACTION_BEHAVIOUR"
)

// boolToken is the lookup key a true/false input is matched against —
// POLITICAL_EXPOSURE's rules are keyed "TRUE" and "FALSE".
func boolToken(value bool) string {
	if value {
		return "TRUE"
	}
	return "FALSE"
}

// f is a small helper for literal float pointers in the seed data below.
func amlFloat(v float64) *float64 { return &v }

// countryRiskRules is the firm's own country risk table, from the Country
// scoring tab of its CUSTOMER AML CFT CPF ASSESSMENT TEMPLATE — not a
// placeholder the way the rest of the seed grid's rules are: this is the
// policy as given, rated on the template's own 1=Low, 2=Medium, 3=High
// scale, and shared by both factors that read a country off the client's
// file: where they are resident or incorporated, and the other
// jurisdictions their funds are expected to move through.
//
// Matched case-insensitively and trimmed, the same as every lookup rule, so
// it carries a few names twice over: the short form the onboarding form's
// own dropdown offers ("Laos") alongside the template's own longer one
// ("Lao People's Democratic Republic"), so either spelling a client's file
// might carry still finds the same rating.
var countryRiskRules = []models.AmlRiskFactorRule{
	{MatchValue: "AFGHANISTAN", Rating: models.AmlRatingLow, SortOrder: 10},
	{MatchValue: "ALBANIA", Rating: models.AmlRatingHigh, SortOrder: 20},
	{MatchValue: "ALGERIA", Rating: models.AmlRatingLow, SortOrder: 30},
	{MatchValue: "AMERICAN SAMOA", Rating: models.AmlRatingHigh, SortOrder: 40},
	{MatchValue: "ANDORRA", Rating: models.AmlRatingHigh, SortOrder: 50},
	{MatchValue: "ANGOLA", Rating: models.AmlRatingLow, SortOrder: 60},
	{MatchValue: "ANGUILLA", Rating: models.AmlRatingHigh, SortOrder: 70},
	{MatchValue: "ANTARCTICA", Rating: models.AmlRatingHigh, SortOrder: 80},
	{MatchValue: "ANTIGUA AND BARBUDA", Rating: models.AmlRatingHigh, SortOrder: 90},
	{MatchValue: "ARGENTINA", Rating: models.AmlRatingHigh, SortOrder: 100},
	{MatchValue: "ARMENIA", Rating: models.AmlRatingHigh, SortOrder: 110},
	{MatchValue: "ARUBA", Rating: models.AmlRatingHigh, SortOrder: 120},
	{MatchValue: "AUSTRALIA", Rating: models.AmlRatingHigh, SortOrder: 130},
	{MatchValue: "AUSTRIA", Rating: models.AmlRatingHigh, SortOrder: 140},
	{MatchValue: "AZERBAIJAN", Rating: models.AmlRatingHigh, SortOrder: 150},
	{MatchValue: "BAHAMAS", Rating: models.AmlRatingHigh, SortOrder: 160},
	{MatchValue: "BAHRAIN", Rating: models.AmlRatingHigh, SortOrder: 170},
	{MatchValue: "BANGLADESH", Rating: models.AmlRatingHigh, SortOrder: 180},
	{MatchValue: "BARBADOS", Rating: models.AmlRatingHigh, SortOrder: 190},
	{MatchValue: "BELARUS", Rating: models.AmlRatingLow, SortOrder: 200},
	{MatchValue: "BELGIUM", Rating: models.AmlRatingHigh, SortOrder: 210},
	{MatchValue: "BELIZE", Rating: models.AmlRatingLow, SortOrder: 220},
	{MatchValue: "BENIN", Rating: models.AmlRatingHigh, SortOrder: 230},
	{MatchValue: "BERMUDA", Rating: models.AmlRatingHigh, SortOrder: 240},
	{MatchValue: "BHUTAN", Rating: models.AmlRatingHigh, SortOrder: 250},
	{MatchValue: "BOLIVIA", Rating: models.AmlRatingHigh, SortOrder: 260},
	{MatchValue: "BOSNIA AND HERZEGOVINA", Rating: models.AmlRatingLow, SortOrder: 270},
	{MatchValue: "BOTSWANA", Rating: models.AmlRatingHigh, SortOrder: 280},
	{MatchValue: "BOUVET ISLAND", Rating: models.AmlRatingHigh, SortOrder: 290},
	{MatchValue: "BRAZIL", Rating: models.AmlRatingHigh, SortOrder: 300},
	{MatchValue: "BRITISH INDIAN OCEAN TERRITORY", Rating: models.AmlRatingHigh, SortOrder: 310},
	{MatchValue: "BRITISH VIRGIN ISLANDS", Rating: models.AmlRatingLow, SortOrder: 320},
	{MatchValue: "BRUNEI", Rating: models.AmlRatingHigh, SortOrder: 330},
	{MatchValue: "BRUNEI DARUSSALAM", Rating: models.AmlRatingHigh, SortOrder: 340},
	{MatchValue: "BULGARIA", Rating: models.AmlRatingHigh, SortOrder: 350},
	{MatchValue: "BURKINA FASO", Rating: models.AmlRatingMedium, SortOrder: 360},
	{MatchValue: "BURUNDI", Rating: models.AmlRatingMedium, SortOrder: 370},
	{MatchValue: "CABO VERDE", Rating: models.AmlRatingHigh, SortOrder: 380},
	{MatchValue: "CAMBODIA", Rating: models.AmlRatingHigh, SortOrder: 390},
	{MatchValue: "CAMEROON", Rating: models.AmlRatingHigh, SortOrder: 400},
	{MatchValue: "CANADA", Rating: models.AmlRatingHigh, SortOrder: 410},
	{MatchValue: "CAPE VERDE", Rating: models.AmlRatingHigh, SortOrder: 420},
	{MatchValue: "CAYMAN ISLANDS", Rating: models.AmlRatingLow, SortOrder: 430},
	{MatchValue: "CENTRAL AFRICAN REPUBLIC", Rating: models.AmlRatingHigh, SortOrder: 440},
	{MatchValue: "CHAD", Rating: models.AmlRatingHigh, SortOrder: 450},
	{MatchValue: "CHANNEL ISLANDS AND GUERNSEY", Rating: models.AmlRatingHigh, SortOrder: 460},
	{MatchValue: "CHILE", Rating: models.AmlRatingHigh, SortOrder: 470},
	{MatchValue: "CHINA", Rating: models.AmlRatingMedium, SortOrder: 480},
	{MatchValue: "CHRISTMAS ISLAND", Rating: models.AmlRatingHigh, SortOrder: 490},
	{MatchValue: "COCOS (KEELING) ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 500},
	{MatchValue: "COLOMBIA", Rating: models.AmlRatingHigh, SortOrder: 510},
	{MatchValue: "COMOROS", Rating: models.AmlRatingHigh, SortOrder: 520},
	{MatchValue: "CONGO", Rating: models.AmlRatingLow, SortOrder: 530},
	{MatchValue: "CONGO, DEMOCRATIC REPUBLIC OF", Rating: models.AmlRatingHigh, SortOrder: 540},
	{MatchValue: "COOK ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 550},
	{MatchValue: "COSTA RICA", Rating: models.AmlRatingHigh, SortOrder: 560},
	{MatchValue: "CROATIA", Rating: models.AmlRatingHigh, SortOrder: 570},
	{MatchValue: "CUBA", Rating: models.AmlRatingLow, SortOrder: 580},
	{MatchValue: "CYPRUS", Rating: models.AmlRatingHigh, SortOrder: 590},
	{MatchValue: "CZECH REPUBLIC", Rating: models.AmlRatingHigh, SortOrder: 600},
	{MatchValue: "CZECHIA", Rating: models.AmlRatingHigh, SortOrder: 610},
	{MatchValue: "DEMOCRATIC REPUBLIC OF THE CONGO", Rating: models.AmlRatingHigh, SortOrder: 620},
	{MatchValue: "DENMARK", Rating: models.AmlRatingHigh, SortOrder: 630},
	{MatchValue: "DJIBOUTI", Rating: models.AmlRatingHigh, SortOrder: 640},
	{MatchValue: "DOMINICA", Rating: models.AmlRatingHigh, SortOrder: 650},
	{MatchValue: "DOMINICAN REPUBLIC", Rating: models.AmlRatingHigh, SortOrder: 660},
	{MatchValue: "EAST TIMOR", Rating: models.AmlRatingHigh, SortOrder: 670},
	{MatchValue: "EASTERN CARIBBEAN STATES", Rating: models.AmlRatingHigh, SortOrder: 680},
	{MatchValue: "ECUADOR", Rating: models.AmlRatingLow, SortOrder: 690},
	{MatchValue: "EGYPT", Rating: models.AmlRatingHigh, SortOrder: 700},
	{MatchValue: "EL SALVADOR", Rating: models.AmlRatingHigh, SortOrder: 710},
	{MatchValue: "EQUATORIAL GUINEA", Rating: models.AmlRatingHigh, SortOrder: 720},
	{MatchValue: "ERITREA", Rating: models.AmlRatingMedium, SortOrder: 730},
	{MatchValue: "ESTONIA", Rating: models.AmlRatingHigh, SortOrder: 740},
	{MatchValue: "ESWATINI", Rating: models.AmlRatingHigh, SortOrder: 750},
	{MatchValue: "ETHIOPIA", Rating: models.AmlRatingMedium, SortOrder: 760},
	{MatchValue: "EU COUNTRIES", Rating: models.AmlRatingHigh, SortOrder: 770},
	{MatchValue: "EUROPA", Rating: models.AmlRatingHigh, SortOrder: 780},
	{MatchValue: "EUROPEAN UNIT", Rating: models.AmlRatingHigh, SortOrder: 790},
	{MatchValue: "FALKLAND ISLANDS (MALVINAS)", Rating: models.AmlRatingHigh, SortOrder: 800},
	{MatchValue: "FAROE ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 810},
	{MatchValue: "FIJI", Rating: models.AmlRatingHigh, SortOrder: 820},
	{MatchValue: "FINLAND", Rating: models.AmlRatingHigh, SortOrder: 830},
	{MatchValue: "FRANCE", Rating: models.AmlRatingHigh, SortOrder: 840},
	{MatchValue: "FRENCH GUIANA", Rating: models.AmlRatingHigh, SortOrder: 850},
	{MatchValue: "FRENCH POLYNESIA", Rating: models.AmlRatingHigh, SortOrder: 860},
	{MatchValue: "FRENCH SOUTHERN TERRITORIES", Rating: models.AmlRatingHigh, SortOrder: 870},
	{MatchValue: "GABON", Rating: models.AmlRatingHigh, SortOrder: 880},
	{MatchValue: "GAMBIA", Rating: models.AmlRatingHigh, SortOrder: 890},
	{MatchValue: "GEORGIA", Rating: models.AmlRatingHigh, SortOrder: 900},
	{MatchValue: "GERMANY", Rating: models.AmlRatingHigh, SortOrder: 910},
	{MatchValue: "GHANA", Rating: models.AmlRatingHigh, SortOrder: 920},
	{MatchValue: "GIBRALTAR", Rating: models.AmlRatingHigh, SortOrder: 930},
	{MatchValue: "GREAT BRITAIN", Rating: models.AmlRatingHigh, SortOrder: 940},
	{MatchValue: "GREECE", Rating: models.AmlRatingHigh, SortOrder: 950},
	{MatchValue: "GREENLAND", Rating: models.AmlRatingHigh, SortOrder: 960},
	{MatchValue: "GRENADA", Rating: models.AmlRatingHigh, SortOrder: 970},
	{MatchValue: "GUADELOUPE", Rating: models.AmlRatingHigh, SortOrder: 980},
	{MatchValue: "GUAM", Rating: models.AmlRatingHigh, SortOrder: 990},
	{MatchValue: "GUATEMALA", Rating: models.AmlRatingHigh, SortOrder: 1000},
	{MatchValue: "GUERNSEY", Rating: models.AmlRatingHigh, SortOrder: 1010},
	{MatchValue: "GUINEA", Rating: models.AmlRatingHigh, SortOrder: 1020},
	{MatchValue: "GUINEA-BISSAU", Rating: models.AmlRatingHigh, SortOrder: 1030},
	{MatchValue: "GUYANA", Rating: models.AmlRatingLow, SortOrder: 1040},
	{MatchValue: "HAITI", Rating: models.AmlRatingHigh, SortOrder: 1050},
	{MatchValue: "HEARD AND MCDONALD ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 1060},
	{MatchValue: "HOLY SEE (VATICAN CITY STATE)", Rating: models.AmlRatingHigh, SortOrder: 1070},
	{MatchValue: "HONDURAS", Rating: models.AmlRatingHigh, SortOrder: 1080},
	{MatchValue: "HONG KONG", Rating: models.AmlRatingHigh, SortOrder: 1090},
	{MatchValue: "HUNGARY", Rating: models.AmlRatingHigh, SortOrder: 1100},
	{MatchValue: "ICELAND", Rating: models.AmlRatingHigh, SortOrder: 1110},
	{MatchValue: "INDIA", Rating: models.AmlRatingHigh, SortOrder: 1120},
	{MatchValue: "INDONESIA", Rating: models.AmlRatingMedium, SortOrder: 1130},
	{MatchValue: "IRAN", Rating: models.AmlRatingLow, SortOrder: 1140},
	{MatchValue: "IRAN (ISLAMIC REPUBLIC OF)", Rating: models.AmlRatingLow, SortOrder: 1150},
	{MatchValue: "IRAQ", Rating: models.AmlRatingLow, SortOrder: 1160},
	{MatchValue: "IRELAND", Rating: models.AmlRatingHigh, SortOrder: 1170},
	{MatchValue: "ISLE OF MAN", Rating: models.AmlRatingHigh, SortOrder: 1180},
	{MatchValue: "ISRAEL", Rating: models.AmlRatingHigh, SortOrder: 1190},
	{MatchValue: "ITALY", Rating: models.AmlRatingHigh, SortOrder: 1200},
	{MatchValue: "IVORY COAST", Rating: models.AmlRatingHigh, SortOrder: 1210},
	{MatchValue: "JAMAICA", Rating: models.AmlRatingHigh, SortOrder: 1220},
	{MatchValue: "JAPAN", Rating: models.AmlRatingHigh, SortOrder: 1230},
	{MatchValue: "JERSEY", Rating: models.AmlRatingLow, SortOrder: 1240},
	{MatchValue: "JORDAN", Rating: models.AmlRatingHigh, SortOrder: 1250},
	{MatchValue: "KAZAKHSTAN", Rating: models.AmlRatingHigh, SortOrder: 1260},
	{MatchValue: "KENYA", Rating: models.AmlRatingHigh, SortOrder: 1270},
	{MatchValue: "KIRIBATI", Rating: models.AmlRatingHigh, SortOrder: 1280},
	{MatchValue: "KUWAIT", Rating: models.AmlRatingHigh, SortOrder: 1290},
	{MatchValue: "KYRGYZSTAN", Rating: models.AmlRatingHigh, SortOrder: 1300},
	{MatchValue: "LAO PEOPLE'S DEMOCRATIC REPUBLIC", Rating: models.AmlRatingLow, SortOrder: 1310},
	{MatchValue: "LAOS", Rating: models.AmlRatingLow, SortOrder: 1320},
	{MatchValue: "LATVIA", Rating: models.AmlRatingHigh, SortOrder: 1330},
	{MatchValue: "LEBANON", Rating: models.AmlRatingLow, SortOrder: 1340},
	{MatchValue: "LESOTHO", Rating: models.AmlRatingHigh, SortOrder: 1350},
	{MatchValue: "LIBERIA", Rating: models.AmlRatingHigh, SortOrder: 1360},
	{MatchValue: "LIBYA", Rating: models.AmlRatingLow, SortOrder: 1370},
	{MatchValue: "LIECHTENSTEIN", Rating: models.AmlRatingHigh, SortOrder: 1380},
	{MatchValue: "LITHUANIA", Rating: models.AmlRatingHigh, SortOrder: 1390},
	{MatchValue: "LUXEMBOURG", Rating: models.AmlRatingHigh, SortOrder: 1400},
	{MatchValue: "MACAU", Rating: models.AmlRatingHigh, SortOrder: 1410},
	{MatchValue: "MACEDONIA", Rating: models.AmlRatingHigh, SortOrder: 1420},
	{MatchValue: "MADAGASCAR", Rating: models.AmlRatingHigh, SortOrder: 1430},
	{MatchValue: "MALAWI", Rating: models.AmlRatingHigh, SortOrder: 1440},
	{MatchValue: "MALAYSIA", Rating: models.AmlRatingHigh, SortOrder: 1450},
	{MatchValue: "MALDIVES", Rating: models.AmlRatingHigh, SortOrder: 1460},
	{MatchValue: "MALI", Rating: models.AmlRatingHigh, SortOrder: 1470},
	{MatchValue: "MALTA", Rating: models.AmlRatingHigh, SortOrder: 1480},
	{MatchValue: "MARSHALL ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 1490},
	{MatchValue: "MARTINIQUE", Rating: models.AmlRatingHigh, SortOrder: 1500},
	{MatchValue: "MAURITANIA", Rating: models.AmlRatingHigh, SortOrder: 1510},
	{MatchValue: "MAURITIUS", Rating: models.AmlRatingLow, SortOrder: 1520},
	{MatchValue: "MAYOTTE", Rating: models.AmlRatingHigh, SortOrder: 1530},
	{MatchValue: "MEXICO", Rating: models.AmlRatingMedium, SortOrder: 1540},
	{MatchValue: "MICRONESIA", Rating: models.AmlRatingHigh, SortOrder: 1550},
	{MatchValue: "MICRONESIA, FEDERATED STATES OF", Rating: models.AmlRatingHigh, SortOrder: 1560},
	{MatchValue: "MOLDOVA", Rating: models.AmlRatingHigh, SortOrder: 1570},
	{MatchValue: "MONACO", Rating: models.AmlRatingHigh, SortOrder: 1580},
	{MatchValue: "MONGOLIA", Rating: models.AmlRatingHigh, SortOrder: 1590},
	{MatchValue: "MONTSERRAT", Rating: models.AmlRatingHigh, SortOrder: 1600},
	{MatchValue: "MOROCCO", Rating: models.AmlRatingHigh, SortOrder: 1610},
	{MatchValue: "MOZAMBIQUE", Rating: models.AmlRatingHigh, SortOrder: 1620},
	{MatchValue: "MYANMAR", Rating: models.AmlRatingLow, SortOrder: 1630},
	{MatchValue: "NAMIBIA", Rating: models.AmlRatingHigh, SortOrder: 1640},
	{MatchValue: "NAURU", Rating: models.AmlRatingHigh, SortOrder: 1650},
	{MatchValue: "NEPAL", Rating: models.AmlRatingHigh, SortOrder: 1660},
	{MatchValue: "NETHERLANDS", Rating: models.AmlRatingHigh, SortOrder: 1670},
	{MatchValue: "NETHERLANDS ANTILLES", Rating: models.AmlRatingHigh, SortOrder: 1680},
	{MatchValue: "NEW CALEDONIA", Rating: models.AmlRatingHigh, SortOrder: 1690},
	{MatchValue: "NEW ZEALAND", Rating: models.AmlRatingHigh, SortOrder: 1700},
	{MatchValue: "NICARAGUA", Rating: models.AmlRatingHigh, SortOrder: 1710},
	{MatchValue: "NIGER", Rating: models.AmlRatingHigh, SortOrder: 1720},
	{MatchValue: "NIGERIA", Rating: models.AmlRatingMedium, SortOrder: 1730},
	{MatchValue: "NIUE", Rating: models.AmlRatingHigh, SortOrder: 1740},
	{MatchValue: "NORFOLK ISLAND", Rating: models.AmlRatingHigh, SortOrder: 1750},
	{MatchValue: "NORTH KOREA", Rating: models.AmlRatingLow, SortOrder: 1760},
	{MatchValue: "NORTH MACEDONIA", Rating: models.AmlRatingHigh, SortOrder: 1770},
	{MatchValue: "NORTHERN MARIANA ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 1780},
	{MatchValue: "NORWAY", Rating: models.AmlRatingHigh, SortOrder: 1790},
	{MatchValue: "OMAN", Rating: models.AmlRatingHigh, SortOrder: 1800},
	{MatchValue: "PAKISTAN", Rating: models.AmlRatingHigh, SortOrder: 1810},
	{MatchValue: "PALAU", Rating: models.AmlRatingHigh, SortOrder: 1820},
	{MatchValue: "PALESTINE", Rating: models.AmlRatingHigh, SortOrder: 1830},
	{MatchValue: "PALESTINE, STATE OF", Rating: models.AmlRatingHigh, SortOrder: 1840},
	{MatchValue: "PANAMA", Rating: models.AmlRatingLow, SortOrder: 1850},
	{MatchValue: "PAPUA NEW GUINEA", Rating: models.AmlRatingLow, SortOrder: 1860},
	{MatchValue: "PARAGUAY", Rating: models.AmlRatingHigh, SortOrder: 1870},
	{MatchValue: "PEOPLES REPUBLIC OF CHINA", Rating: models.AmlRatingMedium, SortOrder: 1880},
	{MatchValue: "PERU", Rating: models.AmlRatingHigh, SortOrder: 1890},
	{MatchValue: "PHILIPPINES", Rating: models.AmlRatingHigh, SortOrder: 1900},
	{MatchValue: "PITCAIRN", Rating: models.AmlRatingHigh, SortOrder: 1910},
	{MatchValue: "POLAND", Rating: models.AmlRatingLow, SortOrder: 1920},
	{MatchValue: "PORTUGAL", Rating: models.AmlRatingHigh, SortOrder: 1930},
	{MatchValue: "PUERTO RICO", Rating: models.AmlRatingHigh, SortOrder: 1940},
	{MatchValue: "QATAR", Rating: models.AmlRatingHigh, SortOrder: 1950},
	{MatchValue: "REPUBLIC OF CHINA (TAIWAN)", Rating: models.AmlRatingHigh, SortOrder: 1960},
	{MatchValue: "ROMANIA", Rating: models.AmlRatingHigh, SortOrder: 1970},
	{MatchValue: "RUSSIA", Rating: models.AmlRatingHigh, SortOrder: 1980},
	{MatchValue: "RUSSIAN FEDERATION", Rating: models.AmlRatingHigh, SortOrder: 1990},
	{MatchValue: "RWANDA", Rating: models.AmlRatingHigh, SortOrder: 2000},
	{MatchValue: "RÉUNION", Rating: models.AmlRatingHigh, SortOrder: 2010},
	{MatchValue: "SAINT KITTS AND NEVIS", Rating: models.AmlRatingHigh, SortOrder: 2020},
	{MatchValue: "SAINT LUCIA", Rating: models.AmlRatingHigh, SortOrder: 2030},
	{MatchValue: "SAINT VINCENT AND THE GRENADINES", Rating: models.AmlRatingHigh, SortOrder: 2040},
	{MatchValue: "SAMOA", Rating: models.AmlRatingHigh, SortOrder: 2050},
	{MatchValue: "SAN MARINO", Rating: models.AmlRatingHigh, SortOrder: 2060},
	{MatchValue: "SAO TOME AND PRINCIPE", Rating: models.AmlRatingHigh, SortOrder: 2070},
	{MatchValue: "SAUDI ARABIA", Rating: models.AmlRatingHigh, SortOrder: 2080},
	{MatchValue: "SENEGAL", Rating: models.AmlRatingMedium, SortOrder: 2090},
	{MatchValue: "SERBIA", Rating: models.AmlRatingHigh, SortOrder: 2100},
	{MatchValue: "SEYCHELLES", Rating: models.AmlRatingLow, SortOrder: 2110},
	{MatchValue: "SIERRA LEONE", Rating: models.AmlRatingHigh, SortOrder: 2120},
	{MatchValue: "SINGAPORE", Rating: models.AmlRatingHigh, SortOrder: 2130},
	{MatchValue: "SLOVAKIA", Rating: models.AmlRatingHigh, SortOrder: 2140},
	{MatchValue: "SLOVENIA", Rating: models.AmlRatingHigh, SortOrder: 2150},
	{MatchValue: "SOLOMON ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2160},
	{MatchValue: "SOMALIA", Rating: models.AmlRatingLow, SortOrder: 2170},
	{MatchValue: "SOUTH AFRICA", Rating: models.AmlRatingHigh, SortOrder: 2180},
	{MatchValue: "SOUTH GEORGIA AND THE SOUTH SANDWICH ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2190},
	{MatchValue: "SOUTH KOREA", Rating: models.AmlRatingMedium, SortOrder: 2200},
	{MatchValue: "SOUTH SUDAN", Rating: models.AmlRatingLow, SortOrder: 2210},
	{MatchValue: "SPAIN", Rating: models.AmlRatingHigh, SortOrder: 2220},
	{MatchValue: "SRI LANKA", Rating: models.AmlRatingHigh, SortOrder: 2230},
	{MatchValue: "ST. HELENA", Rating: models.AmlRatingHigh, SortOrder: 2240},
	{MatchValue: "ST. PIERRE AND MIQUELON", Rating: models.AmlRatingHigh, SortOrder: 2250},
	{MatchValue: "ST. VINCENT AND THE GRENADINES", Rating: models.AmlRatingHigh, SortOrder: 2260},
	{MatchValue: "SUDAN", Rating: models.AmlRatingLow, SortOrder: 2270},
	{MatchValue: "SURINAME", Rating: models.AmlRatingHigh, SortOrder: 2280},
	{MatchValue: "SVALBARD AND JAN MAYEN ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2290},
	{MatchValue: "SWAZILAND", Rating: models.AmlRatingHigh, SortOrder: 2300},
	{MatchValue: "SWEDEN", Rating: models.AmlRatingHigh, SortOrder: 2310},
	{MatchValue: "SWITZERLAND", Rating: models.AmlRatingLow, SortOrder: 2320},
	{MatchValue: "SYRIA", Rating: models.AmlRatingLow, SortOrder: 2330},
	{MatchValue: "SYRIAN ARAB REPUBLIC", Rating: models.AmlRatingLow, SortOrder: 2340},
	{MatchValue: "TAIWAN", Rating: models.AmlRatingHigh, SortOrder: 2350},
	{MatchValue: "TAJIKISTAN", Rating: models.AmlRatingHigh, SortOrder: 2360},
	{MatchValue: "TANZANIA", Rating: models.AmlRatingHigh, SortOrder: 2370},
	{MatchValue: "THAILAND", Rating: models.AmlRatingHigh, SortOrder: 2380},
	{MatchValue: "TIMOR-LESTE", Rating: models.AmlRatingHigh, SortOrder: 2390},
	{MatchValue: "TOGO", Rating: models.AmlRatingHigh, SortOrder: 2400},
	{MatchValue: "TOKELAU", Rating: models.AmlRatingHigh, SortOrder: 2410},
	{MatchValue: "TONGA", Rating: models.AmlRatingHigh, SortOrder: 2420},
	{MatchValue: "TRINIDAD AND TOBAGO", Rating: models.AmlRatingHigh, SortOrder: 2430},
	{MatchValue: "TUNISIA", Rating: models.AmlRatingHigh, SortOrder: 2440},
	{MatchValue: "TURKEY", Rating: models.AmlRatingHigh, SortOrder: 2450},
	{MatchValue: "TURKMENISTAN", Rating: models.AmlRatingHigh, SortOrder: 2460},
	{MatchValue: "TURKS AND CAICOS ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2470},
	{MatchValue: "TUVALU", Rating: models.AmlRatingHigh, SortOrder: 2480},
	{MatchValue: "UGANDA", Rating: models.AmlRatingMedium, SortOrder: 2490},
	{MatchValue: "UKRAINE", Rating: models.AmlRatingLow, SortOrder: 2500},
	{MatchValue: "UNITED ARAB EMIRATES", Rating: models.AmlRatingHigh, SortOrder: 2510},
	{MatchValue: "UNITED KINGDOM", Rating: models.AmlRatingHigh, SortOrder: 2520},
	{MatchValue: "UNITED STATES", Rating: models.AmlRatingHigh, SortOrder: 2530},
	{MatchValue: "UNITED STATES MINOR OUTLYING ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2540},
	{MatchValue: "UNITED STATES OF AMERICA", Rating: models.AmlRatingHigh, SortOrder: 2550},
	{MatchValue: "URUGUAY", Rating: models.AmlRatingHigh, SortOrder: 2560},
	{MatchValue: "UZBEKISTAN", Rating: models.AmlRatingHigh, SortOrder: 2570},
	{MatchValue: "VANUATU", Rating: models.AmlRatingHigh, SortOrder: 2580},
	{MatchValue: "VATICAN CITY", Rating: models.AmlRatingHigh, SortOrder: 2590},
	{MatchValue: "VENEZUELA", Rating: models.AmlRatingLow, SortOrder: 2600},
	{MatchValue: "VIETNAM", Rating: models.AmlRatingHigh, SortOrder: 2610},
	{MatchValue: "VIRGIN ISLANDS (U.S.)", Rating: models.AmlRatingHigh, SortOrder: 2620},
	{MatchValue: "WALLIS AND FUTUNA ISLANDS", Rating: models.AmlRatingHigh, SortOrder: 2630},
	{MatchValue: "WEST AFRICA", Rating: models.AmlRatingHigh, SortOrder: 2640},
	{MatchValue: "WESTERN SAHARA", Rating: models.AmlRatingHigh, SortOrder: 2650},
	{MatchValue: "WORLDWIDE", Rating: models.AmlRatingLow, SortOrder: 2660},
	{MatchValue: "YEMEN", Rating: models.AmlRatingLow, SortOrder: 2670},
	{MatchValue: "YUGOSLAVIA", Rating: models.AmlRatingHigh, SortOrder: 2680},
	{MatchValue: "ZAMBIA", Rating: models.AmlRatingHigh, SortOrder: 2690},
	{MatchValue: "ZIMBABWE", Rating: models.AmlRatingLow, SortOrder: 2700},
}

// defaultAmlFactors is the grid as the firm's template sets it out, used to
// seed a fresh install. Every weight starts equal, which scores exactly as
// the template's plain average does. The rules below are provisional —
// placeholders so the grid computes something from the day it is seeded —
// and are the first thing the risk desk should set to the firm's actual
// policy on the AML Risk Model screen before relying on this for real
// customers. Nothing here is a judgement this system is entitled to make on
// the firm's behalf.
var defaultAmlFactors = []struct {
	Factor models.AmlRiskFactor
	Rules  []models.AmlRiskFactorRule
}{
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionCustomer, Code: AmlFactorCustomerType,
			Name:        "Customer Type",
			Description: "What kind of customer this is — an individual, a corporate, a bank or other financial institution, a trust or a pension scheme — and the inherent risk that carries. Computed from the client type recorded in Section 1.",
			Weight:      1, SortOrder: 10, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "INDIVIDUAL", Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: "CORPORATE", Rating: models.AmlRatingMedium, SortOrder: 20},
			{MatchValue: "PENSION", Rating: models.AmlRatingLow, SortOrder: 30},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionCustomer, Code: AmlFactorSourceOfWealth,
			Name:        "Source of Wealth/Funds",
			Description: "Where the money being placed came from. Computed from the source-of-funds classification captured at onboarding.",
			Weight:      1, SortOrder: 20, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: models.SourceOfFundsSalary, Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: models.SourceOfFundsPension, Rating: models.AmlRatingLow, SortOrder: 20},
			{MatchValue: models.SourceOfFundsInvestment, Rating: models.AmlRatingLow, SortOrder: 30},
			{MatchValue: models.SourceOfFundsShareholders, Rating: models.AmlRatingLow, SortOrder: 40},
			{MatchValue: models.SourceOfFundsBusiness, Rating: models.AmlRatingMedium, SortOrder: 50},
			{MatchValue: models.SourceOfFundsSaleOfAssets, Rating: models.AmlRatingMedium, SortOrder: 60},
			{MatchValue: models.SourceOfFundsInheritance, Rating: models.AmlRatingMedium, SortOrder: 70},
			{MatchValue: models.SourceOfFundsLoan, Rating: models.AmlRatingMedium, SortOrder: 80},
			{MatchValue: models.SourceOfFundsOther, Rating: models.AmlRatingMedium, SortOrder: 90},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionCustomer, Code: AmlFactorPoliticalExposure,
			Name:        "Political Exposure",
			Description: "Whether the customer — or for a corporate, any beneficial owner — is a politically exposed person.",
			Weight:      1, SortOrder: 30, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "FALSE", Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: "TRUE", Rating: models.AmlRatingHigh, SortOrder: 20},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionProduct, Code: AmlFactorProductsUsed,
			Name:        "Investment Products Used",
			Description: "The products the customer is expected to hold, and how exposed each is to misuse. Computed from the expected product captured at onboarding.",
			Weight:      1, SortOrder: 10, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: models.InstrumentFixedDeposit, Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: models.InstrumentSukuk, Rating: models.AmlRatingLow, SortOrder: 20},
			{MatchValue: models.InstrumentUnitTrust, Rating: models.AmlRatingMedium, SortOrder: 30},
			{MatchValue: models.InstrumentEquity, Rating: models.AmlRatingMedium, SortOrder: 40},
			{MatchValue: models.InstrumentProperty, Rating: models.AmlRatingMedium, SortOrder: 50},
			{MatchValue: "OTHER", Rating: models.AmlRatingMedium, SortOrder: 60},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionProduct, Code: AmlFactorInstrumentComplex,
			Name:        "Complexity of Instruments",
			Description: "How far the instrument's own complexity could obscure the beneficial owner or the flow of funds. Computed from the same expected product.",
			Weight:      1, SortOrder: 20, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: models.InstrumentFixedDeposit, Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: models.InstrumentSukuk, Rating: models.AmlRatingLow, SortOrder: 20},
			{MatchValue: models.InstrumentUnitTrust, Rating: models.AmlRatingMedium, SortOrder: 30},
			{MatchValue: models.InstrumentEquity, Rating: models.AmlRatingMedium, SortOrder: 40},
			{MatchValue: models.InstrumentProperty, Rating: models.AmlRatingHigh, SortOrder: 50},
			{MatchValue: "OTHER", Rating: models.AmlRatingMedium, SortOrder: 60},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionGeographic, Code: AmlFactorCountryOfOperation,
			Name:        "Country of Residence/Operation",
			Description: "Where the customer is resident or incorporated, against that jurisdiction's AML/CFT standing. Computed from the nationality or place of incorporation on file, rated against the firm's own country risk table.",
			Weight:      1, SortOrder: 10, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: countryRiskRules,
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionGeographic, Code: AmlFactorTransactionCountries,
			Name:        "Countries Involved in Transactions",
			Description: "The jurisdictions the customer's funds are expected to move through, besides where they reside. Computed from what was declared at onboarding; the worst-rated country named decides the factor.",
			Weight:      1, SortOrder: 20, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingLow,
		},
		Rules: countryRiskRules,
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionTransactional, Code: AmlFactorExpectedActivity,
			Name:        "Expected Activity Level",
			Description: "The size of activity expected, against what the customer's profile would explain. Computed from the expected annual amount captured at onboarding.",
			Weight:      1, SortOrder: 10, RuleType: models.AmlRuleThreshold, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{UpperBound: amlFloat(1_000_000), Rating: models.AmlRatingLow, SortOrder: 10},
			{UpperBound: amlFloat(10_000_000), Rating: models.AmlRatingMedium, SortOrder: 20},
			{UpperBound: nil, Rating: models.AmlRatingHigh, SortOrder: 30},
		},
	},
	{
		Factor: models.AmlRiskFactor{
			Dimension: models.AmlDimensionTransactional, Code: AmlFactorTransactionBehaviour,
			Name:        "Transaction Behavior",
			Description: "How the customer expects to transact. Necessarily the clerk's expectation at onboarding — nothing has been transacted yet — computed from the pattern captured on the form.",
			Weight:      1, SortOrder: 20, RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
		},
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: models.TransactionPatternRegular, Rating: models.AmlRatingLow, SortOrder: 10},
			{MatchValue: models.TransactionPatternLumpSum, Rating: models.AmlRatingMedium, SortOrder: 20},
			{MatchValue: models.TransactionPatternIrregular, Rating: models.AmlRatingHigh, SortOrder: 30},
			{MatchValue: models.TransactionPatternOther, Rating: models.AmlRatingMedium, SortOrder: 40},
		},
	},
}

// EnsureAmlRiskFactorsSeeded lays down the template's grid, with provisional
// rules, on a fresh install. It never touches a catalogue that already has
// rows: the weights and rules there are the firm's, and a boot must not
// restate them.
func EnsureAmlRiskFactorsSeeded() {
	var count int64
	if err := DB.Model(&models.AmlRiskFactor{}).Count(&count).Error; err != nil || count > 0 {
		return
	}
	now := time.Now()
	for _, seed := range defaultAmlFactors {
		factor := seed.Factor
		factor.ID = uuid.NewString()
		factor.Active = true
		factor.CreatedAt, factor.UpdatedAt = now, now
		if err := DB.Create(&factor).Error; err != nil {
			return
		}
		rules := make([]models.AmlRiskFactorRule, 0, len(seed.Rules))
		for _, rule := range seed.Rules {
			rule.ID = uuid.NewString()
			rule.FactorID = factor.ID
			rule.CreatedAt, rule.UpdatedAt = now, now
			rules = append(rules, rule)
		}
		if len(rules) > 0 {
			if err := DB.Create(&rules).Error; err != nil {
				return
			}
		}
	}
}

// BackfillCountryRiskRules replaces the single-country placeholder the two
// geographic factors were seeded with before the firm's real country table
// existed, on a deployment that was already running when it arrived.
//
// EnsureAmlRiskFactorsSeeded only ever lays the grid down once, on a wholly
// empty catalogue — exactly as it should, since the weights and rules
// thereafter belong to the risk desk, and a boot must never overwrite what
// they have since set. This is the one deliberate exception, on the same
// reasoning rbac.go's revokeSeparatedDuties runs on: a placeholder is not a
// policy decision anyone made, so replacing it once with the firm's actual
// template is closing a gap, not overriding a choice. Narrow on purpose — a
// factor is only ever touched here if its rules are still exactly the
// single "KENYA" placeholder EnsureAmlRiskFactorsSeeded laid down; the risk
// desk building out its own table even partially, on either factor, takes
// it out of this migration's reach for good.
func BackfillCountryRiskRules() {
	for _, code := range []string{AmlFactorCountryOfOperation, AmlFactorTransactionCountries} {
		var factor models.AmlRiskFactor
		err := DB.Preload("Rules").Where("code = ?", code).First(&factor).Error
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				slog.Error("Could not read a geographic AML factor to backfill its country table",
					"code", code, "error", err)
			}
			continue
		}
		if len(factor.Rules) != 1 || factor.Rules[0].MatchValue != "KENYA" {
			continue // already built out, by the risk desk or a previous run
		}

		now := time.Now()
		rules := make([]models.AmlRiskFactorRule, len(countryRiskRules))
		for i, rule := range countryRiskRules {
			rule.ID = uuid.NewString()
			rule.FactorID = factor.ID
			rule.CreatedAt, rule.UpdatedAt = now, now
			rules[i] = rule
		}

		err = DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("factor_id = ?", factor.ID).Delete(&models.AmlRiskFactorRule{}).Error; err != nil {
				return err
			}
			return tx.Create(&rules).Error
		})
		if err != nil {
			slog.Error("Could not backfill a geographic AML factor's country table",
				"code", code, "error", err)
			continue
		}
		slog.Info("Backfilled the firm's country risk table onto an AML factor",
			"code", code, "countries", len(rules))
	}
}

// AmlDimensionWeights is one dimension of the grid with its factors.
type AmlDimensionWeights struct {
	Dimension string                 `json:"dimension"`
	Name      string                 `json:"name"`
	Factors   []models.AmlRiskFactor `json:"factors"`
	// What the dimension's weights add to, so a screen can show each factor's
	// share of its dimension without working it out itself.
	TotalWeight float64 `json:"total_weight"`
}

// AmlRiskGrid is the whole catalogue, grouped as the template prints it.
type AmlRiskGrid struct {
	Dimensions []AmlDimensionWeights `json:"dimensions"`
	// The bands a total score falls into, so the screen and the assessment
	// document agree on where the thresholds are.
	Bands []AmlRiskBand `json:"bands"`
}

// ListAmlRiskFactors returns the grid, each factor with its rules. Inactive
// factors are left out unless asked for: they exist only so past assessments
// still read.
func ListAmlRiskFactors(includeInactive bool) (*AmlRiskGrid, error) {
	query := DB.Preload("Rules", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order")
	}).Order("sort_order, code")
	if !includeInactive {
		query = query.Where("active = ?", true)
	}
	var factors []models.AmlRiskFactor
	if err := query.Find(&factors).Error; err != nil {
		return nil, err
	}

	byDimension := map[string][]models.AmlRiskFactor{}
	for i := range factors {
		normaliseFactorRules(&factors[i])
		byDimension[factors[i].Dimension] = append(byDimension[factors[i].Dimension], factors[i])
	}

	grid := &AmlRiskGrid{
		Dimensions: make([]AmlDimensionWeights, 0, len(models.AmlDimensions)),
		Bands:      AmlRiskBands(),
	}
	for _, dimension := range models.AmlDimensions {
		rows := byDimension[dimension]
		if rows == nil {
			rows = []models.AmlRiskFactor{}
		}
		total := 0.0
		for _, factor := range rows {
			total += factor.Weight
		}
		grid.Dimensions = append(grid.Dimensions, AmlDimensionWeights{
			Dimension:   dimension,
			Name:        models.AmlDimensionNames[dimension],
			Factors:     rows,
			TotalWeight: round4(total),
		})
	}
	return grid, nil
}

// activeAmlFactors is the grid an assessment is scored against, in display
// order, each with its rules loaded.
func activeAmlFactors() ([]models.AmlRiskFactor, error) {
	var factors []models.AmlRiskFactor
	err := DB.Preload("Rules", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("sort_order")
	}).Where("active = ?", true).Order("dimension, sort_order, code").Find(&factors).Error
	if err != nil {
		return nil, err
	}
	for i := range factors {
		normaliseFactorRules(&factors[i])
	}
	return factors, nil
}

// normaliseFactorRules turns the nil slice GORM leaves a factor with no
// rules bearing into an empty one. A nil slice marshals to JSON "null" —
// with or without omitempty — and the frontend reads a factor's rules
// unconditionally as an array, so a freshly created factor (which carries
// none, by design) would otherwise hand it undefined/null and crash on
// first read.
func normaliseFactorRules(factor *models.AmlRiskFactor) {
	if factor.Rules == nil {
		factor.Rules = []models.AmlRiskFactorRule{}
	}
}

// AmlFactorUpdate is what the risk desk may change about a factor. The code,
// dimension and rule type are not among them: an assessment records the
// code, and changing the rule type out from under a factor would make its
// existing rules meaningless without a redesign of them anyway.
type AmlFactorUpdate struct {
	Name        *string  `json:"name"`
	Description *string  `json:"description"`
	Weight      *float64 `json:"weight"`
	// The wording of a custom factor's onboarding question. Rewording is
	// allowed; the input type is not, for the same reason the rule type is
	// not — answers already captured were given to a question of this shape,
	// and reinterpreting them as another shape would silently rescore every
	// client who had answered it.
	Prompt        *string `json:"prompt"`
	DefaultRating *int    `json:"default_rating"`
	Active        *bool   `json:"active"`
	SortOrder     *int    `json:"sort_order"`
}

// maxAmlFactorWeight caps a weight at something a person can reason about.
// The figure is relative, so a factor weighted a thousand against its
// neighbours is not a calibration but a mistake.
const maxAmlFactorWeight = 100

// UpdateAmlRiskFactor retunes one factor's weight, default rating or active
// state. Reserved to the roles holding aml_risk:configure, which the route
// enforces.
//
// A dimension is never left with nothing in it: its score is the weighted
// mean of its factors, so the last active factor cannot be deactivated
// without the dimension ceasing to have a score at all, and the total
// ceasing to sit on the 4–12 scale the bands are drawn on.
func UpdateAmlRiskFactor(actor *models.User, factorID string, input AmlFactorUpdate) (*models.AmlRiskFactor, error) {
	factor, err := getAmlRiskFactor(factorID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now(), "updated_by": actor.ID}
	var changes []string

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, BadRequest("The factor's name is required")
		}
		if len(name) > 160 {
			return nil, BadRequest("The factor's name must be 160 characters or fewer")
		}
		if name != factor.Name {
			updates["name"] = name
			changes = append(changes, fmt.Sprintf("renamed to %s", name))
		}
	}
	if input.Description != nil {
		updates["description"] = strings.TrimSpace(*input.Description)
	}
	if input.SortOrder != nil {
		updates["sort_order"] = *input.SortOrder
	}
	if input.Prompt != nil {
		prompt := strings.TrimSpace(*input.Prompt)
		if factor.Source != models.AmlFactorCustom {
			return nil, BadRequest("This factor has no onboarding question of its own; it is computed from a field already on the form")
		}
		if prompt == "" {
			return nil, BadRequest("The question is required. To stop asking it, deactivate the factor instead.")
		}
		if len(prompt) > 255 {
			return nil, BadRequest("The question must be 255 characters or fewer")
		}
		if prompt != factor.Prompt {
			updates["prompt"] = prompt
			changes = append(changes, fmt.Sprintf("question reworded to %q", prompt))
		}
	}

	weight, active := factor.Weight, factor.Active
	if input.Weight != nil {
		weight = *input.Weight
		if weight <= 0 {
			return nil, BadRequest("A weight must be greater than nought. To stop assessing a factor, deactivate it instead.")
		}
		if weight > maxAmlFactorWeight {
			return nil, BadRequest(fmt.Sprintf("A weight is relative to the other factors in its dimension; %g is beyond the %d this allows.",
				weight, maxAmlFactorWeight))
		}
		if weight != factor.Weight {
			updates["weight"] = weight
			changes = append(changes, fmt.Sprintf("weight %g → %g", factor.Weight, weight))
		}
	}
	if input.DefaultRating != nil {
		rating := *input.DefaultRating
		if rating < models.AmlRatingLow || rating > models.AmlRatingHigh {
			return nil, BadRequest(fmt.Sprintf("The default rating must be %d (low), %d (medium) or %d (high)",
				models.AmlRatingLow, models.AmlRatingMedium, models.AmlRatingHigh))
		}
		if rating != factor.DefaultRating {
			updates["default_rating"] = rating
			changes = append(changes, fmt.Sprintf("default rating %d → %d", factor.DefaultRating, rating))
		}
	}
	if input.Active != nil && *input.Active != factor.Active {
		active = *input.Active
		updates["active"] = active
		if active {
			changes = append(changes, "reactivated")
		} else {
			changes = append(changes, "deactivated")
		}
	}

	if !active {
		var remaining int64
		if err := DB.Model(&models.AmlRiskFactor{}).
			Where("dimension = ? AND active = ? AND id <> ?", factor.Dimension, true, factor.ID).
			Count(&remaining).Error; err != nil {
			return nil, err
		}
		if remaining == 0 {
			return nil, Conflict(fmt.Sprintf(
				"%s would be left with no factor to score. Every dimension needs at least one, since the total is the four dimensions added together.",
				models.AmlDimensionNames[factor.Dimension]))
		}
	}

	if err := DB.Model(&models.AmlRiskFactor{}).Where("id = ?", factor.ID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	if len(changes) > 0 {
		RecordAudit(actor, AuditModuleRisk, "Retuned AML risk factor", factor.Code,
			strings.Join(changes, "; "))
	}

	return getAmlRiskFactor(factor.ID)
}

func getAmlRiskFactor(factorID string) (*models.AmlRiskFactor, error) {
	var factor models.AmlRiskFactor
	err := DB.Preload("Rules", func(tx *gorm.DB) *gorm.DB { return tx.Order("sort_order") }).
		Where("id = ? OR code = ?", factorID, strings.ToUpper(strings.TrimSpace(factorID))).
		First(&factor).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Risk factor not found")
		}
		return nil, err
	}
	normaliseFactorRules(&factor)
	return &factor, nil
}

// AmlFactorRuleInput is one row of a factor's scoring table as the risk desk
// edits it.
type AmlFactorRuleInput struct {
	// LOOKUP only.
	MatchValue string `json:"match_value"`
	// THRESHOLD only; omit for the catch-all band.
	UpperBound *float64 `json:"upper_bound"`
	Rating     int      `json:"rating"`
}

// buildFactorRules validates a scoring table and returns the rows to write.
// Shared by the two ways a table arrives — replacing one on an existing
// factor, and creating a custom question complete with its answers — so a
// table cannot be accepted through one path that the other would refuse.
//
// Nothing is written here, and the rows come back in the order they will be
// scored in: a threshold table is sorted by upper bound, because
// ratingForThreshold takes the first band a value does not exceed.
func buildFactorRules(factor models.AmlRiskFactor, inputs []AmlFactorRuleInput) ([]models.AmlRiskFactorRule, error) {
	if len(inputs) == 0 {
		return []models.AmlRiskFactorRule{}, nil
	}
	if len(inputs) > 200 {
		return nil, BadRequest("A factor's scoring table is limited to 200 rows")
	}

	rules := make([]models.AmlRiskFactorRule, 0, len(inputs))
	now := time.Now()
	catchAll := false
	seen := map[string]bool{}
	for i, input := range inputs {
		if input.Rating < models.AmlRatingLow || input.Rating > models.AmlRatingHigh {
			return nil, BadRequest(fmt.Sprintf("Row %d: rating must be %d (low), %d (medium) or %d (high)",
				i+1, models.AmlRatingLow, models.AmlRatingMedium, models.AmlRatingHigh))
		}
		rule := models.AmlRiskFactorRule{
			ID: uuid.NewString(), FactorID: factor.ID, Rating: input.Rating,
			SortOrder: i, CreatedAt: now, UpdatedAt: now,
		}
		switch factor.RuleType {
		case models.AmlRuleThreshold:
			if input.UpperBound == nil {
				if catchAll {
					return nil, BadRequest("Only one row may be left with no upper bound — it is the catch-all for everything above the others")
				}
				catchAll = true
			} else if *input.UpperBound < 0 {
				return nil, BadRequest(fmt.Sprintf("Row %d: the upper bound cannot be negative", i+1))
			}
			rule.UpperBound = input.UpperBound
		default: // LOOKUP
			value := strings.ToUpper(strings.TrimSpace(input.MatchValue))
			if value == "" {
				return nil, BadRequest(fmt.Sprintf("Row %d needs a value to match", i+1))
			}
			if seen[value] {
				return nil, BadRequest(fmt.Sprintf("%q is matched by more than one row", value))
			}
			seen[value] = true
			rule.MatchValue = value
		}
		rules = append(rules, rule)
	}

	// A true/false question is matched against rules keyed TRUE and FALSE —
	// the same keys the built-in Political Exposure factor uses — so a table
	// that names anything else could never be matched by an answer.
	if factor.InputType == models.AmlInputBoolean {
		for _, rule := range rules {
			if rule.MatchValue != "TRUE" && rule.MatchValue != "FALSE" {
				return nil, BadRequest(fmt.Sprintf(
					"%q is a yes/no question, so its rules match TRUE and FALSE; %q can never be answered",
					factor.Prompt, rule.MatchValue))
			}
		}
	}

	if factor.RuleType == models.AmlRuleThreshold {
		sort.Slice(rules, func(i, j int) bool {
			if rules[i].UpperBound == nil {
				return false
			}
			if rules[j].UpperBound == nil {
				return true
			}
			return *rules[i].UpperBound < *rules[j].UpperBound
		})
		for i := range rules {
			rules[i].SortOrder = i
		}
	}
	return rules, nil
}

// SetAmlRiskFactorRules replaces a factor's whole scoring table. Reserved to
// aml_risk:configure. Taken as a whole set rather than row by row, the same
// way the weights draft is: a table half-updated mid-edit would score
// whichever customer happened to save a client file in between the two
// writes on a table that made no sense yet.
func SetAmlRiskFactorRules(actor *models.User, factorID string, inputs []AmlFactorRuleInput) (*models.AmlRiskFactor, error) {
	factor, err := getAmlRiskFactor(factorID)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, BadRequest("A factor needs at least one rule; set the default rating instead to score everything the same")
	}

	rules, err := buildFactorRules(*factor, inputs)
	if err != nil {
		return nil, err
	}
	now := time.Now()

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("factor_id = ?", factor.ID).Delete(&models.AmlRiskFactorRule{}).Error; err != nil {
			return err
		}
		return tx.Create(&rules).Error
	})
	if err != nil {
		return nil, err
	}

	if err := DB.Model(&models.AmlRiskFactor{}).Where("id = ?", factor.ID).
		Updates(map[string]any{"updated_at": now, "updated_by": actor.ID}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Reset AML risk factor rules", factor.Code,
		fmt.Sprintf("%d row(s)", len(rules)))

	return getAmlRiskFactor(factor.ID)
}

// CreateAmlRiskFactorInput adds a factor the template did not carry.
//
// Two kinds come through here. Without a prompt it is a BUILT_IN factor: a
// line on the grid with no input of its own, which scores at its default
// rating until a field of the client's file is wired to it in code. With a
// prompt it is a CUSTOM factor, and the prompt is the question the onboarding
// form puts to the clerk — which is what lets the senior risk desk decide
// what is collected from a client, and not merely what the answer counts
// for, without waiting for a release.
type CreateAmlRiskFactorInput struct {
	Dimension   string  `json:"dimension"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Weight      float64 `json:"weight"`
	RuleType    string  `json:"rule_type"`

	// The question to ask at onboarding, and how it is answered. Giving a
	// prompt is what makes the factor CUSTOM; the input type then decides the
	// rule type, so the two cannot be set against each other.
	Prompt    string `json:"prompt"`
	InputType string `json:"input_type"`
	// The factor's scoring table, optional but wanted for a SELECT question:
	// its rows are both what each answer scores and the list of answers the
	// form offers, so a SELECT with no rules is a question with no options
	// and cannot be put on the form at all.
	Rules []AmlFactorRuleInput `json:"rules"`

	DefaultRating int `json:"default_rating"`
	SortOrder     int `json:"sort_order"`
}

// ruleTypeForInput is the rule type a custom question's answers have to be
// scored by. An amount is banded, everything else is matched against a value,
// so this is a consequence of the input type rather than a separate choice —
// asking for both would only let them be set to contradict each other.
func ruleTypeForInput(inputType string) string {
	if inputType == models.AmlInputNumber {
		return models.AmlRuleThreshold
	}
	return models.AmlRuleLookup
}

// CreateAmlRiskFactor adds a factor to a dimension. Reserved to the same
// roles that may retune a weight or a rule: adding a factor changes what
// every future assessment scores just as surely as either does. A factor
// added this way has no field of the client's own file wired to it, so it
// always scores at its default rating until that wiring is added in code —
// which the assessment screen says plainly, under "no input captured."
func CreateAmlRiskFactor(actor *models.User, input CreateAmlRiskFactorInput) (*models.AmlRiskFactor, error) {
	dimension, ok := matchChoice(input.Dimension, models.AmlDimensions)
	if !ok {
		return nil, BadRequest("Dimension must be one of " + strings.Join(models.AmlDimensions, ", "))
	}
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	if code == "" {
		return nil, BadRequest("A factor needs a code; it is what an assessment records against it")
	}
	if len(code) > 60 {
		return nil, BadRequest("The code must be 60 characters or fewer")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("The factor's name is required")
	}
	weight := input.Weight
	if weight == 0 {
		weight = 1
	}
	if weight < 0 || weight > maxAmlFactorWeight {
		return nil, BadRequest(fmt.Sprintf("A weight must be greater than nought and at most %d", maxAmlFactorWeight))
	}
	ruleType, ok := matchChoice(input.RuleType, []string{models.AmlRuleLookup, models.AmlRuleThreshold})
	if !ok {
		ruleType = models.AmlRuleLookup
	}

	// A prompt is what distinguishes a question the clerk is asked from a
	// grid line with no input of its own.
	prompt := strings.TrimSpace(input.Prompt)
	source, inputType := models.AmlFactorBuiltIn, ""
	if prompt != "" {
		if len(prompt) > 255 {
			return nil, BadRequest("The question must be 255 characters or fewer")
		}
		inputType, ok = matchChoice(input.InputType, models.AmlInputTypes)
		if !ok {
			return nil, BadRequest("A question needs an input type: " + strings.Join(models.AmlInputTypes, ", "))
		}
		source = models.AmlFactorCustom
		// Derived, not asked for: see ruleTypeForInput.
		ruleType = ruleTypeForInput(inputType)
	} else if strings.TrimSpace(input.InputType) != "" {
		return nil, BadRequest("An input type describes how a question is answered, so the question itself is required with it")
	}
	defaultRating := input.DefaultRating
	if defaultRating == 0 {
		defaultRating = models.AmlRatingMedium
	}
	if defaultRating < models.AmlRatingLow || defaultRating > models.AmlRatingHigh {
		return nil, BadRequest(fmt.Sprintf("The default rating must be %d (low), %d (medium) or %d (high)",
			models.AmlRatingLow, models.AmlRatingMedium, models.AmlRatingHigh))
	}

	var clash models.AmlRiskFactor
	err := DB.Where("code = ?", code).First(&clash).Error
	if err == nil {
		return nil, Conflict("A risk factor with the code " + code + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	now := time.Now()
	factor := models.AmlRiskFactor{
		ID:            uuid.NewString(),
		Dimension:     dimension,
		Code:          code,
		Name:          name,
		Description:   strings.TrimSpace(input.Description),
		Weight:        weight,
		RuleType:      ruleType,
		DefaultRating: defaultRating,
		Active:        true,
		SortOrder:     input.SortOrder,
		Source:        source,
		Prompt:        prompt,
		InputType:     inputType,
		UpdatedBy:     &actor.ID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	// The factor and its scoring table are written together, so a question
	// is never briefly on the onboarding form with no answers to offer.
	rules, err := buildFactorRules(factor, input.Rules)
	if err != nil {
		return nil, err
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&factor).Error; err != nil {
			return err
		}
		if len(rules) == 0 {
			return nil
		}
		return tx.Create(&rules).Error
	})
	if err != nil {
		return nil, err
	}
	factor.Rules = rules

	detail := fmt.Sprintf("%s, weighted %g", models.AmlDimensionNames[dimension], weight)
	if source == models.AmlFactorCustom {
		detail += fmt.Sprintf(", asked at onboarding as %q (%s)", prompt, strings.ToLower(inputType))
	}
	if len(rules) == 0 {
		detail += ", no rules yet — scores at the default rating"
	} else {
		detail += fmt.Sprintf(", %d rule(s)", len(rules))
	}
	RecordAudit(actor, AuditModuleRisk, "Added AML risk factor", factor.Code, detail)
	normaliseFactorRules(&factor)
	return &factor, nil
}

/* ---- The questions the onboarding form puts to the clerk ---- */

// AmlQuestion is one question the senior risk desk added to the onboarding
// form, as the form needs it: what to ask, how it is answered, and for a
// SELECT the answers on offer.
//
// The options are the factor's own rule rows. That is the point of deriving
// them rather than storing a separate option list: every answer a clerk can
// give is one the senior risk officer has already decided the risk of, so a
// question can never return an answer the model cannot score.
type AmlQuestion struct {
	FactorCode string `json:"factor_code"`
	Dimension  string `json:"dimension"`
	Name       string `json:"name"`
	Prompt     string `json:"prompt"`
	InputType  string `json:"input_type"`
	// SELECT only: the values to offer, in the order the rules are kept.
	Options []string `json:"options"`
}

// AmlOnboardingQuestions is what the capture form must ask beyond the
// template's own fields — the senior risk desk's additions, in grid order.
//
// A SELECT question whose factor has no rules yet is left out. It has no
// answers to offer, so putting it on the form would give the clerk a
// required-looking question they could not answer; until the senior officer
// builds its table the factor simply scores at its default rating, which is
// what a factor with no input has always done here.
func AmlOnboardingQuestions() ([]AmlQuestion, error) {
	factors, err := activeAmlFactors()
	if err != nil {
		return nil, err
	}

	questions := make([]AmlQuestion, 0, len(factors))
	for _, factor := range factors {
		if factor.Source != models.AmlFactorCustom || strings.TrimSpace(factor.Prompt) == "" {
			continue
		}
		question := AmlQuestion{
			FactorCode: factor.Code,
			Dimension:  factor.Dimension,
			Name:       factor.Name,
			Prompt:     factor.Prompt,
			InputType:  factor.InputType,
			Options:    []string{},
		}
		if factor.InputType == models.AmlInputSelect {
			for _, rule := range factor.Rules {
				if rule.MatchValue != "" {
					question.Options = append(question.Options, rule.MatchValue)
				}
			}
			if len(question.Options) == 0 {
				slog.Warn("A custom AML question has no answers to offer and was left off the onboarding form",
					"factor", factor.Code)
				continue
			}
		}
		questions = append(questions, question)
	}
	return questions, nil
}

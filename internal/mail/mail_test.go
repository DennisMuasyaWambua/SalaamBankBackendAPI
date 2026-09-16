package mail

import "testing"

func TestSplitSenderKeepsABareAddress(t *testing.T) {
	address, header, err := splitSender("no-reply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if address != "no-reply@example.com" || header != "no-reply@example.com" {
		t.Fatalf("got %q / %q", address, header)
	}
}

func TestSplitSenderSeparatesADisplayName(t *testing.T) {
	address, header, err := splitSender("Salaam Fund Management <no-reply@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	// The envelope gets the bare address; the header keeps the name.
	if address != "no-reply@example.com" {
		t.Fatalf("envelope address %q", address)
	}
	if header != `"Salaam Fund Management" <no-reply@example.com>` {
		t.Fatalf("header %q", header)
	}
}

func TestSplitSenderRejectsGarbage(t *testing.T) {
	for _, raw := range []string{"not an address", "Name <>", "<a@b.c> trailing", "a@b.c, d@e.f"} {
		if _, _, err := splitSender(raw); err == nil {
			t.Errorf("%q was accepted", raw)
		}
	}
}

func TestLoadDefaultsSenderToUsername(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USERNAME", "svc@example.com")
	t.Setenv("SMTP_FROM", "")
	c, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if c.from != "svc@example.com" || c.fromHeader != "svc@example.com" || c.port != "587" {
		t.Fatalf("got %+v", c)
	}
}

func TestLoadReportsAMalformedSender(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_FROM", "Salaam Fund Management no-reply@example.com")
	if _, err := load(); err == nil {
		t.Fatal("malformed SMTP_FROM was accepted")
	}
	if CheckConfiguration() == nil {
		t.Fatal("CheckConfiguration did not surface it")
	}
}

func TestUnsetHostIsNotAnError(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_FROM", "")
	t.Setenv("SMTP_USERNAME", "")
	if err := CheckConfiguration(); err != nil {
		t.Fatal(err)
	}
	if Configured() {
		t.Fatal("reported configured with no host")
	}
}

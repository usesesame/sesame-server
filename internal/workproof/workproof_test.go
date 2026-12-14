package workproof

import (
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testKey = DeriveKey("fixture-pepper-fixture-pepper-fixture")

func Solve(t *testing.T, token string, difficulty int) string {
	t.Helper()
	for counter := 0; counter < 1<<26; counter++ {
		candidate := strconv.Itoa(counter)
		sum := sha256.Sum256([]byte(token + "." + candidate))
		if leadingZeroBits(sum[:]) >= difficulty {
			return candidate
		}
	}
	t.Fatal("no solution found")
	return ""
}

func failingCounter(t *testing.T, token string, difficulty int) string {
	t.Helper()
	for counter := 0; counter < 1<<20; counter++ {
		candidate := strconv.Itoa(counter)
		sum := sha256.Sum256([]byte(token + "." + candidate))
		if leadingZeroBits(sum[:]) < difficulty {
			return candidate
		}
	}
	t.Fatal("no failing counter found")
	return ""
}

func TestAcceptsASolvedChallenge(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, err := Issue(testKey, "register", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if challenge.ExpiresAt != now.Add(TTL) || challenge.Bits != 10 {
		t.Fatalf("unexpected challenge %+v", challenge)
	}
	spent, err := Verify(testKey, challenge.Token, Solve(t, challenge.Token, 10), "register", 10, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(spent.Digest) != 32 || spent.ExpiresAt != challenge.ExpiresAt {
		t.Fatalf("unexpected spent record %+v", spent)
	}
	again, err := Issue(testKey, "register", 10, now)
	if err != nil || again.Token == challenge.Token {
		t.Fatal("two challenges issued at the same time must differ")
	}
}

func TestRefusesChangedOrForeignChallenges(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 8, now)
	counter := Solve(t, challenge.Token, 8)
	parts := strings.Split(challenge.Token, ".")

	easier := append([]string{}, parts...)
	easier[3] = "1"
	cases := map[string]struct {
		token, counter, purpose string
		key                     Key
		want                    error
	}{
		"other purpose":   {challenge.Token, counter, "abuse-report", testKey, ErrInvalid},
		"other key":       {challenge.Token, counter, "register", DeriveKey("another-pepper-another-pepper-another"), ErrInvalid},
		"lowered bits":    {strings.Join(easier, "."), counter, "register", testKey, ErrInvalid},
		"bad signature":   {strings.Join(parts[:5], ".") + ".AAAA", counter, "register", testKey, ErrInvalid},
		"bad encoding":    {strings.Join(parts[:5], ".") + ".!!", counter, "register", testKey, ErrMalformed},
		"too few parts":   {strings.Join(parts[:5], "."), counter, "register", testKey, ErrMalformed},
		"wrong version":   {"v2." + strings.Join(parts[1:], "."), counter, "register", testKey, ErrMalformed},
		"oversized token": {challenge.Token + strings.Repeat("A", 256), counter, "register", testKey, ErrMalformed},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(tc.key, tc.token, tc.counter, tc.purpose, 8, now); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRefusesExpiredAndFarFutureChallenges(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 8, now)
	counter := Solve(t, challenge.Token, 8)
	if _, err := Verify(testKey, challenge.Token, counter, "register", 8, challenge.ExpiresAt); !errors.Is(err, ErrExpired) {
		t.Fatalf("expiry moment: got %v", err)
	}
	if _, err := Verify(testKey, challenge.Token, counter, "register", 8, now.Add(-clockSkew-time.Second)); !errors.Is(err, ErrExpired) {
		t.Fatalf("far future: got %v", err)
	}
	if _, err := Verify(testKey, challenge.Token, counter, "register", 8, now.Add(-clockSkew+time.Second)); err != nil {
		t.Fatalf("within skew: got %v", err)
	}
}

func TestRefusesTooEasyAndOverlyHardChallenges(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 8, now)
	counter := Solve(t, challenge.Token, 8)
	if _, err := Verify(testKey, challenge.Token, counter, "register", 9, now); !errors.Is(err, ErrTooEasy) {
		t.Fatalf("below minimum: got %v", err)
	}
	if _, err := Issue(testKey, "register", MaxBits+1, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("issue above max: got %v", err)
	}
	if _, err := Issue(testKey, "register", 0, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("issue zero bits: got %v", err)
	}
	if _, err := Issue(testKey, "login", 8, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("issue unknown purpose: got %v", err)
	}
	parts := strings.Split(challenge.Token, ".")
	parts[3] = strconv.Itoa(MaxBits + 1)
	payload := strings.Join(parts[:5], ".")
	hard := payload + "." + sign(testKey, payload)
	if _, err := Verify(testKey, hard, counter, "register", 8, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("signed above max: got %v", err)
	}
	parts[3] = "0"
	payload = strings.Join(parts[:5], ".")
	zero := payload + "." + sign(testKey, payload)
	if _, err := Verify(testKey, zero, counter, "register", 0, now); !errors.Is(err, ErrTooEasy) {
		t.Fatalf("signed zero bits: got %v", err)
	}
}

func TestRefusesBadCounters(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 12, now)
	solved := Solve(t, challenge.Token, 12)
	for name, counter := range map[string]string{
		"empty":           "",
		"letters":         "12a",
		"negative":        "-1",
		"leading zero":    "0" + solved,
		"too long":        strings.Repeat("9", 21),
		"plus sign":       "+" + solved,
		"space":           " " + solved,
		"not enough zero": failingCounter(t, challenge.Token, 12),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(testKey, challenge.Token, counter, "register", 12, now); err == nil {
				t.Fatal("expected a refusal")
			}
		})
	}
	if _, err := Verify(testKey, challenge.Token, solved, "register", 12, now); err != nil {
		t.Fatalf("solved counter: %v", err)
	}
}

func TestCountsLeadingZeroBits(t *testing.T) {
	for _, tc := range []struct {
		in   []byte
		want int
	}{
		{[]byte{0x80}, 0}, {[]byte{0x01}, 7}, {[]byte{0x00, 0x40}, 9}, {[]byte{0x00, 0x00}, 16},
	} {
		if got := leadingZeroBits(tc.in); got != tc.want {
			t.Fatalf("%x: got %d want %d", tc.in, got, tc.want)
		}
	}
}

func solvingCounterWithPrefix(t *testing.T, token, prefix string, difficulty int) string {
	t.Helper()
	for counter := 1; counter < 1<<20; counter++ {
		candidate := prefix + strconv.Itoa(counter)
		sum := sha256.Sum256([]byte(token + "." + candidate))
		if leadingZeroBits(sum[:]) >= difficulty {
			return candidate
		}
	}
	t.Fatal("no solving counter found")
	return ""
}

func TestRefusesSolvingCountersInANonCanonicalForm(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 4, now)
	leadingZero := solvingCounterWithPrefix(t, challenge.Token, "0", 4)
	if _, err := Verify(testKey, challenge.Token, leadingZero, "register", 4, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("leading zero %q: got %v", leadingZero, err)
	}
	tooLong := solvingCounterWithPrefix(t, challenge.Token, strings.Repeat("9", 20), 4)
	if len(tooLong) <= maxCounter {
		t.Fatalf("counter %q is not over the limit", tooLong)
	}
	if _, err := Verify(testKey, challenge.Token, tooLong, "register", 4, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("too long %q: got %v", tooLong, err)
	}
}

func TestRefusesEveryOtherSpellingOfAChallenge(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	challenge, _ := Issue(testKey, "register", 1, now)
	counter := Solve(t, challenge.Token, 1)
	spent, err := Verify(testKey, challenge.Token, counter, "register", 1, now)
	if err != nil {
		t.Fatal(err)
	}
	payload := challenge.Token[:strings.LastIndex(challenge.Token, ".")]
	if want := sha256.Sum256([]byte(payload)); string(spent.Digest) != string(want[:]) {
		t.Fatal("the spent digest must cover only the signed part of the challenge")
	}
	last := challenge.Token[len(challenge.Token)-1]
	alphabet := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	position := strings.IndexByte(alphabet, last)
	variants := []string{
		challenge.Token[:len(challenge.Token)-1] + string(alphabet[position^1]),
		challenge.Token[:len(challenge.Token)-1] + string(alphabet[position^2]),
		challenge.Token[:len(challenge.Token)-4] + "\n" + challenge.Token[len(challenge.Token)-4:],
		challenge.Token[:len(challenge.Token)-4] + "\r" + challenge.Token[len(challenge.Token)-4:],
		challenge.Token + "=",
		" " + challenge.Token,
	}
	for _, variant := range variants {
		if _, err := Verify(testKey, variant, Solve(t, variant, 1), "register", 1, now); err == nil {
			t.Fatalf("accepted another spelling %q", variant)
		}
	}
	if _, err := Verify(testKey, strings.Repeat("a", maxToken+1), counter, "register", 1, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("an overlong token: got %v", err)
	}
}

func TestANameCheckProofOnlyPaysForANameCheck(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	check, err := Issue(testKey, "username-check", 8, now)
	if err != nil {
		t.Fatalf("issue a name check: %v", err)
	}
	counter := Solve(t, check.Token, 8)
	if _, err := Verify(testKey, check.Token, counter, "register", 8, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a name check proof spent on sign-up: got %v", err)
	}
	if _, err := Verify(testKey, check.Token, counter, "username-check", 8, now); err != nil {
		t.Fatalf("a name check proof spent on a name check: %v", err)
	}
	signup, _ := Issue(testKey, "register", 8, now)
	if _, err := Verify(testKey, signup.Token, Solve(t, signup.Token, 8), "username-check", 8, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a sign-up proof spent on a name check: got %v", err)
	}
}

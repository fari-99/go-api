// Command genkey creates a post-quantum (ML-DSA) JWK key pair for go-helper's NewJwk.
//
// go-api signs its own JWTs with HMAC (NewJwt), which does not need this. Use it when a
// service moves to NewJwk, or to prepare keys before that move. See "Post-quantum JWT
// keys (ML-DSA)" in README.md.
//
//	go run ./cmd/tasks/genkey                      # ML-DSA-65 into the current directory
//	go run ./cmd/tasks/genkey -alg ML-DSA-87 -out ./keys
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/fari-99/go-helper/token_generator"
)

func main() {
	alg := flag.String("alg", "ML-DSA-65", "signing algorithm: ML-DSA-44, ML-DSA-65 or ML-DSA-87")
	out := flag.String("out", ".", "directory to write the key files to")
	flag.Parse()

	switch *alg {
	case "ML-DSA-44", "ML-DSA-65", "ML-DSA-87":
	default:
		log.Fatalf("unsupported -alg %q, use ML-DSA-44, ML-DSA-65 or ML-DSA-87", *alg)
	}

	key, err := token_generator.GenerateJwkKey(*alg)
	if err != nil {
		log.Fatal(err)
	}

	private, err := key.MarshalPrivate() // the private JWK, keep it secret
	if err != nil {
		log.Fatal(err)
	}

	public, err := key.MarshalPublic() // the public JWK, safe to share
	if err != nil {
		log.Fatal(err)
	}

	if err := os.MkdirAll(*out, 0o700); err != nil {
		log.Fatal(err)
	}

	privatePath := filepath.Join(*out, "mldsa_private.jwk.json")
	publicPath := filepath.Join(*out, "mldsa_public.jwk.json")

	if err := writeNew(privatePath, private, 0o600); err != nil {
		log.Fatal(err)
	}
	if err := writeNew(publicPath, public, 0o644); err != nil {
		log.Fatal(err)
	}

	fmt.Println("alg:    ", *alg)
	fmt.Println("kid:    ", key.Kid)
	fmt.Println("private:", privatePath, "(store it in your secret manager, then delete this file)")
	fmt.Println("public: ", publicPath)
}

// writeNew writes data to a file that must not exist yet, so an existing key is never
// overwritten by accident.
func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s already exists, move or delete it first", path)
		}
		return err
	}

	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

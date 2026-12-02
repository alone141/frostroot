package vm

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
)

// The OpenSSH encodings of an ed25519 key, written here from the standard
// library because the SSH library is imported only by internal/remote.
// Both are small and fixed: PROTOCOL.key in OpenSSH's source describes
// the private key file, RFC 8709 the public key, and ssh-keygen -y reads
// what these functions write back to the same public key (see
// TestOpenSSHKeyFilesMatchWhatSSHKeygenRead).

// sshKeyType is the key type an ed25519 key carries in every encoding.
const sshKeyType = "ssh-ed25519"

// opensshKeyMagic begins the body of an OpenSSH private key file.
const opensshKeyMagic = "openssh-key-v1\x00"

// opensshPrivateKeyBlock is the PEM block type of an OpenSSH private key
// file.
const opensshPrivateKeyBlock = "OPENSSH PRIVATE KEY"

// opensshCipherBlockSize is the block size the private section of an
// unencrypted key is padded to, the one OpenSSH uses for cipher "none".
const opensshCipherBlockSize = 8

// appendSSHString appends value as an SSH string: its length as a
// big-endian uint32, then its bytes.
func appendSSHString(buffer []byte, value []byte) []byte {
	buffer = binary.BigEndian.AppendUint32(buffer, uint32(len(value)))
	return append(buffer, value...)
}

// publicKeyBlob returns publicKey in the SSH wire format: the key type and
// the key, each an SSH string.
func publicKeyBlob(publicKey ed25519.PublicKey) []byte {
	blob := appendSSHString(nil, []byte(sshKeyType))
	return appendSSHString(blob, publicKey)
}

// authorizedKeyLine returns publicKey as one line of an authorized_keys or
// .pub file, "ssh-ed25519 AAAA… comment\n".
func authorizedKeyLine(publicKey ed25519.PublicKey, comment string) []byte {
	return []byte(sshKeyType + " " + base64.StdEncoding.EncodeToString(publicKeyBlob(publicKey)) + " " + comment + "\n")
}

// privateKeyFile returns privateKey as an unencrypted OpenSSH private key
// file, as sshd reads its host key. check is the random number written
// twice into the private section, which tells a reader whether a
// passphrase decrypted it; unencrypted, it only has to be written twice.
func privateKeyFile(privateKey ed25519.PrivateKey, comment string, check uint32) []byte {
	publicKey, _ := privateKey.Public().(ed25519.PublicKey) // always an ed25519.PublicKey
	private := binary.BigEndian.AppendUint32(nil, check)
	private = binary.BigEndian.AppendUint32(private, check)
	private = appendSSHString(private, []byte(sshKeyType))
	private = appendSSHString(private, publicKey)
	// The private key is the seed followed by the public key, as both
	// ed25519.PrivateKey and OpenSSH hold it.
	private = appendSSHString(private, privateKey)
	private = appendSSHString(private, []byte(comment))
	for padding := byte(1); len(private)%opensshCipherBlockSize != 0; padding++ {
		private = append(private, padding)
	}

	body := []byte(opensshKeyMagic)
	body = appendSSHString(body, []byte("none")) // cipher
	body = appendSSHString(body, []byte("none")) // key derivation function
	body = appendSSHString(body, nil)            // its options
	body = binary.BigEndian.AppendUint32(body, 1)
	body = appendSSHString(body, publicKeyBlob(publicKey))
	body = appendSSHString(body, private)
	return pem.EncodeToMemory(&pem.Block{Type: opensshPrivateKeyBlock, Bytes: body})
}

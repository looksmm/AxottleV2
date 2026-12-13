// Local browser-only helpers. No QR or subscription URLs leave the device.
export { renderSVG as qr } from 'uqr';
export { encryptLink as incy } from '@incy/link-encoder/sync';
export { createHappCryptoLink as happ } from '@kastov/cryptohapp';

#!/usr/bin/env bash
# Roda a matriz do experimento E1 (listagem: GET /books).
# Uso: ./run-e1.sh <cliente> <binário do loadtest> <url do gateway> >> e1-raw.txt
#   ex.: ./run-e1.sh loadgen ~/loadtest http://10.0.0.4
# Para cada quantidade de VUs e cada repetição, roda 30 s de carga.
set -u
client=$1
bin=$2
base=$3

for vus in 1 10 50 100 200; do
  for rep in 1 2 3; do
    echo "### client=$client vus=$vus rep=$rep start=$(date +%H:%M:%S)"
    $bin -base "$base" -scenario list -vus "$vus" -duration 30s 2>&1
    sleep 5 # pausa entre execuções
  done
done
echo "### fim $(date +%H:%M:%S)"

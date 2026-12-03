#!/usr/bin/env bash
# Roda a matriz de VUs de um cenário (usado no E3 e no E4).
# Uso: ./run-scenario.sh <cliente> <binário do loadtest> <url do gateway> <cenário> >> eX-raw.txt
#   ex.: ./run-scenario.sh loadgen ~/loadtest http://10.0.0.4 stats
# Para cada quantidade de VUs e cada repetição, roda 30 s de carga.
set -u
client=$1
bin=$2
base=$3
scenario=$4

for vus in 1 10 50 100 200; do
  for rep in 1 2 3; do
    echo "### client=$client scenario=$scenario vus=$vus rep=$rep start=$(date +%H:%M:%S)"
    $bin -base "$base" -scenario "$scenario" -vus "$vus" -duration 30s 2>&1
    sleep 5 # pausa para o banco e o NATS esvaziarem antes da próxima
  done
done
echo "### fim $(date +%H:%M:%S)"
